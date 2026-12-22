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

package containerruntime

import "k8s.io/apimachinery/pkg/util/wait"

// TryLease reports whether the lease of run id in dir could be taken, i.e.
// whether no process holds it, and gives it straight back.
func TryLease(dir, id string) bool {
	f, ok := tryLease(leasePath(dir, id))
	if ok {
		_ = f.Close()
	}

	return ok
}

// LeasePath is the path of run id's lease file in dir.
var LeasePath = leasePath

// SetPullBackoff makes PullImage retry with b until the test ends.
func SetPullBackoff(t interface{ Cleanup(f func()) }, b wait.Backoff) {
	old := pullBackoff
	pullBackoff = b
	t.Cleanup(func() { pullBackoff = old })
}
