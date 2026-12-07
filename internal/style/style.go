/*
Copyright 2026 The Crossplane Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package style contains the shared style for the Crossplane CLI.
package style

import (
	"os"

	"charm.land/glamour/v2"
	"charm.land/glamour/v2/styles"
	"github.com/charmbracelet/x/term"
	"github.com/muesli/termenv"

	_ "embed"
)

// maxWidth caps the width output is wrapped to, to keep paragraphs readable.
const maxWidth = 120

// TerminalWidth returns stdout's width capped at 120, and whether stdout is a
// terminal. The width is 0 when stdout's size can't be read.
func TerminalWidth() (int, bool) {
	return terminalWidth(os.Stdout.Fd(), term.GetSize)
}

// terminalWidth returns fd's width, read with size and capped at 120, and
// whether fd is a terminal. The width is 0 when size fails.
func terminalWidth(fd uintptr, size func(uintptr) (int, int, error)) (int, bool) {
	w, _, _ := size(fd)
	return min(w, maxWidth), term.IsTerminal(fd)
}

// RenderMarkdown formats markdown-formatted text for output to the terminal. If
// anything fails, the raw markdown is returned.
func RenderMarkdown(md string) string {
	wrapWidth, _ := TerminalWidth()

	tr, err := glamour.NewTermRenderer(
		getStyleOpt(),
		glamour.WithWordWrap(wrapWidth),
	)
	if err != nil {
		return md
	}

	formatted, err := tr.Render(md)
	if err != nil {
		return md
	}

	return formatted
}

var (
	//go:embed light.json
	lightStylesheet []byte
	//go:embed dark.json
	darkStylesheet []byte
)

func getStyleOpt() glamour.TermRendererOption {
	if !term.IsTerminal(os.Stdout.Fd()) {
		return glamour.WithStandardStyle(styles.AsciiStyle)
	}

	if termenv.HasDarkBackground() {
		return glamour.WithStylesFromJSONBytes(darkStylesheet)
	}

	return glamour.WithStylesFromJSONBytes(lightStylesheet)
}
