package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// What the working chats wrote while Claude quit. The quit can take a while,
// up to a minute on macOS while Claude asks whether to stop running chats,
// and a chat that finished its reply meanwhile was not cut off.

// transcriptEnd is how long a running chat's transcript was at one moment.
type transcriptEnd struct {
	id, path string
	size     int64
}

// chatsAtWork is runningChats that also says, for each chat at work, how far
// its transcript reached in the very read that found the turn open. A reply
// written a moment later is after that point, and finishedSince sees it.
func chatsAtWork(projectsDir string, now time.Time) (map[string]bool, []transcriptEnd) {
	running := map[string]bool{}
	seen := map[string][]transcriptEnd{}
	paths, _ := filepath.Glob(filepath.Join(projectsDir, "*", "*.jsonl"))
	for _, p := range paths {
		tail, size, mod, err := readTailAt(p, 256<<10)
		if err != nil || now.Sub(mod) > runningWithin {
			continue
		}
		id := strings.TrimSuffix(filepath.Base(p), ".jsonl")
		seen[id] = append(seen[id], transcriptEnd{id, p, size})
		if turnOpen(tail) {
			running[id] = true
		}
	}
	metas, _ := filepath.Glob(filepath.Join(projectsDir, "*", "*", "subagents", "agent-*.meta.json"))
	for _, m := range metas {
		chat := filepath.Base(filepath.Dir(filepath.Dir(m)))
		if running[chat] {
			continue
		}
		info, err := os.Stat(strings.TrimSuffix(m, ".meta.json") + ".jsonl")
		if err != nil || now.Sub(info.ModTime()) > runningWithin {
			continue
		}
		if agentUnfinished(m) {
			running[chat] = true
			if len(seen[chat]) == 0 { // its own transcript is older
				main := filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(m))), chat+".jsonl")
				if info, err := os.Stat(main); err == nil {
					seen[chat] = append(seen[chat], transcriptEnd{chat, main, info.Size()})
				}
			}
		}
	}
	var ends []transcriptEnd
	for id := range running {
		ends = append(ends, seen[id]...)
	}
	return running, ends
}

// readTailAt reads the last n bytes of a file, and says how far into the
// file they reach and when it was written, all from one look at the open
// file: what is added meanwhile is left for later.
func readTailAt(path string, n int64) ([]byte, int64, time.Time, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, time.Time{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, time.Time{}, err
	}
	start := max(0, info.Size()-n)
	data := make([]byte, info.Size()-start)
	k, err := f.ReadAt(data, start)
	if err != nil && err != io.EOF {
		return nil, 0, time.Time{}, err
	}
	return data[:k], start + int64(k), info.ModTime(), nil
}

// finishedSince returns the chats whose transcript got a reply that ended
// the turn after ends was taken: the last message written since then is an
// answer from the model with one of the stop reasons in turnEnds. Only that
// counts. A note that the request was interrupted, which Claude writes as
// it quits, a background agent marked finished, or the time that passed
// all leave a chat counted as cut off.
func finishedSince(ends []transcriptEnd) map[string]bool {
	done := map[string]bool{}
	for _, e := range ends {
		if replyEnded(readFrom(e.path, e.size, 256<<10)) {
			done[e.id] = true
		}
	}
	return done
}

// readFrom reads what was added to a file after offset, at most its last n
// bytes. A file that got shorter was rewritten and gives nothing.
func readFrom(path string, offset, n int64) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() <= offset {
		return nil
	}
	_, _ = f.Seek(max(offset, info.Size()-n), io.SeekStart)
	data, _ := io.ReadAll(f)
	return data
}

// replyEnded reports whether the last message in part of a transcript is a
// real answer from the model that ended its turn. It has to name its model:
// Claude Code's own notes (model "<synthetic>") and records without one do
// not count.
func replyEnded(part []byte) bool {
	lines := bytes.Split(part, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		var e struct {
			Type        string `json:"type"`
			IsSidechain bool   `json:"isSidechain"`
			Message     struct {
				Model      string  `json:"model"`
				StopReason *string `json:"stop_reason"`
			} `json:"message"`
		}
		if json.Unmarshal(lines[i], &e) != nil || e.IsSidechain {
			continue
		}
		switch e.Type {
		case "assistant":
			real := e.Message.Model != "" && e.Message.Model != "<synthetic>"
			return real && e.Message.StopReason != nil && endsTurn(*e.Message.StopReason)
		case "user":
			return false
		}
	}
	return false
}

// turnEnds are the stop reasons with which the model ends its turn. Any
// other, such as tool_use, leaves the turn open.
var turnEnds = []string{"end_turn", "stop_sequence", "max_tokens", "refusal"}

func endsTurn(stopReason string) bool { return slices.Contains(turnEnds, stopReason) }
