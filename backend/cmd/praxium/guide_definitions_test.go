package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// guideFlag is a flag as a command line of the guide writes it (-name or --name).
var guideFlag = regexp.MustCompile(`^--?([a-z][a-z-]*)$`)

// guideCommands are the praxium command lines in the guide of the definitions and the upgrades ("$ praxium ..."), as the words of the
// command (up to the first flag) and the flags they use.
func guideCommands(t *testing.T, guide string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, line := range strings.Split(guide, "\n") {
		rest, ok := strings.CutPrefix(line, "$ praxium ")
		if !ok {
			continue
		}
		var words, flags []string
		for _, field := range strings.Fields(rest) {
			if m := guideFlag.FindStringSubmatch(field); m != nil {
				flags = append(flags, m[1])
			} else if len(flags) == 0 {
				words = append(words, field)
			}
		}
		path := strings.Join(words, " ")
		out[path] = append(out[path], flags...)
	}
	return out
}

// [REQ-818]
// The guide of the definitions and the upgrades speaks of what an operator does, in order: the history and the revert of the
// definitions, the reflection without a restart, going up and back down a version (the check of a version, the acceptance and the
// backup when a version cannot go back), and points at the guide of the organization properties. Every praxium command line it shows
// is a command of this program, and every flag it gives is one the help of that command lists, so the guide cannot keep a command or a
// flag the program no longer has.
func TestTheGuideOfTheDefinitionsSpeaksOfTheCommandsThisProgramHas(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "guides", "definitions-and-upgrades.md"))
	if err != nil {
		t.Fatal(err)
	}
	guide := string(b)
	for _, want := range []string{"org-model.md", "-definitions-poll", "-scope org", "백업"} {
		if !strings.Contains(guide, want) {
			t.Errorf("the guide does not speak of %q", want)
		}
	}
	commands := guideCommands(t, guide)
	order := []string{"definitions history", "definitions revert", "definitions status", "version", "kg definitions accept"}
	last := -1
	for _, path := range order {
		if _, ok := commands[path]; !ok {
			t.Errorf("the guide shows no praxium %s", path)
			continue
		}
		at := strings.Index(guide, "$ praxium "+path)
		if at < last {
			t.Errorf("praxium %s comes before the step it follows", path)
		}
		last = at
	}
	for path, flags := range commands {
		code, help, errText := helpRun(t, append(strings.Fields(path), "--help")...)
		if code != exitOK {
			t.Errorf("praxium %s --help: %d %s", path, code, errText)
			continue
		}
		for _, flag := range flags {
			if !strings.Contains(help, "-"+flag) {
				t.Errorf("praxium %s has no flag %s in its help", path, flag)
			}
		}
	}
}
