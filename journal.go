package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
)

// Claude saves a settings change to config.json.journal first and then to
// config.json. The journal starts with a line
//
//	<sha256 of the data> <sha256 of the config.json it was written over> <same, or ".">
//
// followed by the data. On start, Claude puts a leftover journal into
// config.json, but only while config.json is still the file the journal was
// written over ("-" when there was none); otherwise it drops the journal.
// Claude can quit before its last save reaches config.json. A switch that
// changes config.json then makes Claude drop that save, which shows up as
// "Previous run did not exit cleanly".

func (d desktop) journalPath() string { return d.configPath() + ".journal" }

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// settleJournal does with a leftover journal what Claude does on its next
// start, before the switch changes config.json: it applies a journal written
// over the config.json that is there, so the switch builds on Claude's last
// save, and removes any other journal. Claude would drop it, or, with data
// that is not JSON, apply it and lose its settings. Kept, such a
// journal could fit again once the switch changes config.json, for example
// when clearing the sign-in recreates the file it was written over, and
// Claude would then bring back what it holds. A journal it cannot read as
// one, such as one a newer Claude writes differently, is left alone and the
// switch is called off with errUnknownJournal: removing it could lose what
// Claude saved last. The backup has the journal, so a failed switch puts it
// back.
//
// closed reports whether Claude is still closed. Right before it writes
// config.json or removes the journal, settleJournal checks that, and that
// both files are still as it read them: someone may have started Claude
// again, and Claude may have saved its settings since. Then the switch is
// called off with errSettingsChanged. It reports whether it applied a
// journal; when it did, config.json has changed even if it also returns an
// error.
func settleJournal(d desktop, closed func() bool) (bool, error) {
	j, err := os.ReadFile(d.journalPath())
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	cfg, err := os.ReadFile(d.configPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	noConfig := err != nil
	torn := !bytes.Contains(j, []byte("\n"))
	if !torn && !knownJournal(j) {
		return false, errUnknownJournal
	}
	asRead := func() bool {
		return closed() && sameFile(d.journalPath(), j, false) && sameFile(d.configPath(), cfg, noConfig)
	}
	data, fits := journalFits(j, cfg, noConfig)
	if !asRead() {
		return false, errSettingsChanged
	}
	if fits {
		if err := writeFileAtomic(d.configPath(), data); err != nil {
			return false, err
		}
		cfg, noConfig = data, false
		if !asRead() {
			return true, errSettingsChanged
		}
	}
	return fits, os.Remove(d.journalPath())
}

// sameFile reports whether path still holds data, or is still missing.
func sameFile(path string, data []byte, missing bool) bool {
	now, err := os.ReadFile(path)
	if missing {
		return errors.Is(err, os.ErrNotExist)
	}
	return err == nil && bytes.Equal(now, data)
}

// errSettingsChanged is translated when it is shown, since the language is picked after start.
var errSettingsChanged error = settingsChanged{}

type settingsChanged struct{}

func (settingsChanged) Error() string {
	return tr("Claude was started again or saved its settings while the switch was under way, so the switch was called off. Try again once Claude is running",
		"切换进行时 Claude 又被启动了，或者保存了设置，因此切换已取消。请等 Claude 运行起来后重试")
}

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// errUnknownJournal is translated when it is shown, since the language is picked after start.
var errUnknownJournal error = unknownJournal{}

type unknownJournal struct{}

func (unknownJournal) Error() string {
	return tr("Claude's settings journal (config.json.journal) is not in the form this switcher knows, so the switch was called off and nothing was changed. Claude reads the journal itself when it starts, so the next switch usually works. If this keeps happening, Claude has changed how it saves settings: update the switcher",
		"Claude 的设置日志（config.json.journal）不是此切换器认识的格式，因此切换已取消，没有做任何更改。Claude 启动时会自己读取这个日志，所以下一次切换通常就能成功。如果反复出现，说明 Claude 改变了保存设置的方式：请更新切换器")
}

// knownJournal reports whether j starts with the header line Claude writes:
// the data's digest and one or more digests of the file it was written over,
// each a hex SHA-256, "-" for no file, or "." for none. A journal without a
// whole first line is torn, and Claude drops it; settleJournal checks for that
// first.
func knownJournal(j []byte) bool {
	head, _, ok := bytes.Cut(j, []byte("\n"))
	if !ok {
		return false
	}
	fields := strings.Split(string(head), " ")
	if len(fields) < 2 || !isDigest(fields[0]) {
		return false
	}
	for _, f := range fields[1:] {
		if f != "-" && f != "." && !isDigest(f) {
			return false
		}
	}
	return true
}

func isDigest(s string) bool {
	if len(s) != 2*sha256.Size {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// journalFits returns the journal's data and whether to apply it: whole,
// written over cfg, the config.json that is there now, or over none when
// noConfig, and readable as JSON (Claude skips a leading byte order mark).
// Claude 18.19841.1 would also apply data that is not JSON, then read it as
// empty settings and start over with its defaults. Such a journal is
// removed instead, keeping the config.json that is there.
func journalFits(j, cfg []byte, noConfig bool) ([]byte, bool) {
	nl := bytes.IndexByte(j, '\n')
	if nl < 0 {
		return nil, false
	}
	head, data := strings.Split(string(j[:nl]), " "), j[nl+1:]
	if len(head) < 2 || head[0] != sha256Hex(data) || !json.Valid(bytes.TrimPrefix(data, utf8BOM)) {
		return nil, false
	}
	cur := "-"
	if !noConfig {
		cur = sha256Hex(cfg)
	}
	return data, slices.Contains(head[1:], cur)
}
