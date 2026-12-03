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

package project

import (
	"context"
	"sync"

	"github.com/google/go-containerregistry/pkg/name"
)

// A RepositoryEnsurer makes sure the repositories a push targets exist
// before anything is pushed to them, for registries that require
// repositories to be created up front rather than on first push. An ensurer
// is registered for the whole process and sees every repository pushed to;
// it decides itself which registries it is responsible for and leaves the
// rest alone.
type RepositoryEnsurer interface {
	// EnsureRepository makes sure the given repository exists, creating it
	// when the registry requires that and supports it.
	EnsureRepository(ctx context.Context, repo name.Repository) error
}

// The ensurer is registered once at startup and read per push; a plain
// mutex is plenty. Without one, repositories are assumed to exist or be
// created by the registry on first push.
//
//nolint:gochecknoglobals // The ensurer registration is process-wide by design.
var (
	repositoryEnsurerMu sync.Mutex
	repositoryEnsurer   RepositoryEnsurer
)

// RegisterRepositoryEnsurer registers the repository ensurer pushes call
// before pushing, replacing any previously registered one. For host CLIs
// whose registries require repositories to exist before the first push;
// call it at startup, before any command runs.
func RegisterRepositoryEnsurer(e RepositoryEnsurer) {
	repositoryEnsurerMu.Lock()
	defer repositoryEnsurerMu.Unlock()
	repositoryEnsurer = e
}

// ensureRepository runs the registered repository ensurer for the given
// repository, if one is registered.
func ensureRepository(ctx context.Context, repo name.Repository) error {
	repositoryEnsurerMu.Lock()
	e := repositoryEnsurer
	repositoryEnsurerMu.Unlock()

	if e == nil {
		return nil
	}
	return e.EnsureRepository(ctx, repo)
}
