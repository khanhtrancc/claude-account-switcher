package main

import (
	"fmt"
	"os/exec"
	"strings"
)

// notifyScript takes the texts as arguments, so nothing in them needs quoting.
const notifyScript = `on run argv
	display notification (item 3 of argv) with title (item 1 of argv) subtitle (item 2 of argv)
end run`

func showNotification(app, title, body string) error {
	out, err := exec.Command("osascript", "-e", notifyScript, app, title, body).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
