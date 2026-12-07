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

package style

import (
	"os"
	"testing"

	"github.com/charmbracelet/x/term"
)

func TestTerminalWidth(t *testing.T) {
	type args struct {
		size func(uintptr) (int, int, error)
	}

	type want struct {
		width    int
		terminal bool
	}

	cases := map[string]struct {
		reason string
		args   args
		want   want
	}{
		"NotATerminal": {
			reason: "A pipe is not a terminal, so its size can't be read and the width is 0.",
			args:   args{size: term.GetSize},
			want:   want{width: 0, terminal: false},
		},
		"CappedAt120": {
			reason: "A width wider than 120 is capped at 120.",
			args:   args{size: func(uintptr) (int, int, error) { return 200, 50, nil }},
			want:   want{width: 120, terminal: false},
		},
		"NarrowerThanCap": {
			reason: "A width under 120 is kept as is.",
			args:   args{size: func(uintptr) (int, int, error) { return 80, 50, nil }},
			want:   want{width: 80, terminal: false},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatalf("os.Pipe(): %v", err)
			}
			defer r.Close()
			defer w.Close()

			width, terminal := terminalWidth(w.Fd(), tc.args.size)
			if width != tc.want.width || terminal != tc.want.terminal {
				t.Errorf("\n%s\nterminalWidth(...): want (%d, %t), got (%d, %t)", tc.reason, tc.want.width, tc.want.terminal, width, terminal)
			}
		})
	}
}
