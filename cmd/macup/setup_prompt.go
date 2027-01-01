package main

import (
	"bufio"
	"context"
	"fmt"
	"strings"
)

// setupPrompt asks yes/no questions. Ctrl+C or the end of input stops the
// setup: neither is ever read as an answer.
type setupPrompt struct {
	ctx     context.Context
	rd      *bufio.Reader
	stopped bool
}

// ask prints the question with its default and waits for one line.
func (p *setupPrompt) ask(question string, defaultYes bool) bool {
	if p.stopped {
		return false
	}
	hint := "[y/N]"
	if defaultYes {
		hint = "[Y/n]"
	}
	fmt.Printf("%s %s ", question, hint)

	type line struct {
		text string
		err  error
	}
	got := make(chan line, 1)
	go func() {
		// Left blocked after Ctrl+C: the command is on its way out.
		text, err := p.rd.ReadString('\n')
		got <- line{text, err}
	}()
	var ans line
	select {
	case <-p.ctx.Done():
	case ans = <-got:
	}
	if p.ctx.Err() != nil || ans.err != nil {
		p.stopped = true
		fmt.Println()
		return false
	}
	text := strings.TrimSpace(strings.ToLower(ans.text))
	if text == "" {
		return defaultYes
	}
	return text == "y" || text == "yes"
}

var setupItems = []string{"starter config", "icons", "completions", "Touch ID", "schedule"}

// setupStoppedLine reports how far a stopped setup got.
func setupStoppedLine(done map[string]bool) string {
	var yes, no []string
	for _, item := range setupItems {
		if done[item] {
			yes = append(yes, item)
		} else {
			no = append(no, item)
		}
	}
	if len(yes) == 0 {
		yes = []string{"nothing"}
	}
	return fmt.Sprintf("Setup stopped. Done: %s. Not done: %s.", strings.Join(yes, ", "), strings.Join(no, ", "))
}
