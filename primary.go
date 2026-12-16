package main

import (
	"os"
	"os/exec"
	"strings"
	"time"
)

// primaryDelay is how long a selection must rest before it is offered,
// so that a drag does not start a helper for every character it passes.
const primaryDelay = 250 * time.Millisecond

// setPrimary offers text as the primary selection, which a click of the
// middle button pastes.
//
// The toolkit has no call for it: on X11 it sets the primary selection
// only together with the clipboard, and on Wayland not at all. So a
// helper program takes the text, whichever of them is installed. The
// helper stays behind to serve the selection until another one replaces
// it. Without a helper, nothing happens.
func setPrimary(text string) {
	if text == "" {
		return
	}
	candidates := [][]string{
		{"xclip", "-selection", "primary", "-in"},
		{"xsel", "--primary", "--input"},
	}
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		candidates = append([][]string{{"wl-copy", "--primary", "--type", "text/plain"}}, candidates...)
	}
	for _, args := range candidates {
		path, err := exec.LookPath(args[0])
		if err != nil {
			continue
		}
		cmd := exec.Command(path, args[1:]...)
		cmd.Stdin = strings.NewReader(text)
		go cmd.Run()
		return
	}
}

// primaryText follows a selection that changes while it is dragged, and
// offers it as the primary selection once it rests.
type primaryText struct {
	text  string
	since time.Time
	sent  bool
}

// update takes the selected text as of now. It reports the time at which
// to look again, or the zero time when nothing is pending.
func (p *primaryText) update(text string, now time.Time) time.Time {
	if text != p.text {
		p.text, p.since, p.sent = text, now, false
	}
	if p.sent || text == "" {
		return time.Time{}
	}
	if due := p.since.Add(primaryDelay); now.Before(due) {
		return due
	}
	p.sent = true
	setPrimary(text)
	return time.Time{}
}
