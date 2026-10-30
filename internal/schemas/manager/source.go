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

package manager

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/helper/iofs"
	"github.com/go-git/go-billy/v5/memfs"
	"github.com/go-git/go-git/v5/storage/memory"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/spf13/afero"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"

	"github.com/crossplane/cli/v2/apis/dev/v1alpha1"
	"github.com/crossplane/cli/v2/internal/filesystem"
	"github.com/crossplane/cli/v2/internal/git"
	"github.com/crossplane/cli/v2/pkg/images"
)

// SourceType represents the type of source.
type SourceType string

const (
	// SourceTypeCRD indicates a source containing CRDs/XRDs.
	SourceTypeCRD SourceType = "crd"
	// SourceTypeOpenAPI indicates a source containing OpenAPI specifications.
	SourceTypeOpenAPI SourceType = "openapi"
)

// Source is a source of resources for which schemas can be generated.
type Source interface {
	// ID returns a unique identifier for this source.
	ID() string
	// Version returns a revision identifier for this source.
	Version(ctx context.Context) (string, error)
	// Resources returns a filesystem containing resources for which schemas
	// need to be generated.
	Resources(ctx context.Context) (afero.Fs, error)
	// Type returns the type of source.
	Type() SourceType
}

// calculateFilesystemHash calculates a SHA256 hash of the filesystem contents.
func calculateFilesystemHash(filesystem afero.Fs, sourceType SourceType) (string, error) {
	h := sha256.New()

	var extensions []string
	switch sourceType {
	case SourceTypeCRD:
		extensions = []string{".yaml", ".yml"}
	case SourceTypeOpenAPI:
		extensions = []string{".json"}
	default:
		extensions = []string{".yaml", ".yml", ".json"}
	}

	if err := afero.Walk(filesystem, ".", func(path string, info fs.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}

		ext := strings.ToLower(filepath.Ext(path))
		if !slices.Contains(extensions, ext) {
			return nil
		}

		f, err := filesystem.Open(path)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()

		if _, err := io.Copy(h, f); err != nil {
			return err
		}

		return nil
	}); err != nil {
		return "", err
	}

	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// fsSource is a resource source backed by a filesystem.
type fsSource struct {
	id string
	fs afero.Fs
}

func (f *fsSource) ID() string {
	return "fs://" + f.id
}

func (f *fsSource) Version(_ context.Context) (string, error) {
	return calculateFilesystemHash(f.fs, SourceTypeCRD)
}

func (f *fsSource) Resources(_ context.Context) (afero.Fs, error) {
	return f.fs, nil
}

func (f *fsSource) Type() SourceType {
	return SourceTypeCRD
}

// NewFSSource returns a new filesystem-backed resource source. The id should
// be a stable, location-independent identifier (e.g. a project-relative path)
// since it is persisted in the schema manager's lockfile.
func NewFSSource(id string, fs afero.Fs) Source {
	return &fsSource{id: id, fs: fs}
}

// localSource is a resource source backed by a file or directory in the
// project.
type localSource struct {
	projFS afero.Fs
	path   string
}

func (l *localSource) ID() string {
	return "fs://" + filepath.ToSlash(filepath.Clean(l.path))
}

func (l *localSource) Version(ctx context.Context) (string, error) {
	resources, err := l.Resources(ctx)
	if err != nil {
		return "", err
	}
	return calculateFilesystemHash(resources, SourceTypeCRD)
}

func (l *localSource) Resources(_ context.Context) (afero.Fs, error) {
	info, err := l.projFS.Stat(l.path)
	if err != nil {
		return nil, errors.Wrapf(err, "cannot read local dependency %q", l.path)
	}

	if info.IsDir() {
		return afero.NewBasePathFs(l.projFS, l.path), nil
	}

	// Expose a single file as a filesystem containing just that file, so that
	// its siblings aren't picked up.
	content, err := afero.ReadFile(l.projFS, l.path)
	if err != nil {
		return nil, errors.Wrapf(err, "cannot read local dependency %q", l.path)
	}
	single := afero.NewMemMapFs()
	if err := afero.WriteFile(single, filepath.Base(l.path), content, 0o644); err != nil {
		return nil, errors.Wrapf(err, "cannot stage local dependency %q", l.path)
	}
	return single, nil
}

func (l *localSource) Type() SourceType {
	return SourceTypeCRD
}

// NewLocalSource returns a new resource source backed by a CRD file, or a
// directory of CRDs, at the given path within projFS.
func NewLocalSource(dep v1alpha1.Dependency, projFS afero.Fs) Source {
	return &localSource{projFS: projFS, path: dep.Local.Path}
}

// xpkgSource is a source backed by extracted CRDs from an xpkg. Unlike the
// up CLI, this always generates client-side (never uses pre-packaged schemas).
type xpkgSource struct {
	id      string
	version string
	crdFS   afero.Fs
}

func (s *xpkgSource) ID() string {
	return "xpkg://" + s.id
}

func (s *xpkgSource) Version(_ context.Context) (string, error) {
	return s.version, nil
}

func (s *xpkgSource) Resources(_ context.Context) (afero.Fs, error) {
	return s.crdFS, nil
}

func (s *xpkgSource) Type() SourceType {
	return SourceTypeCRD
}

// NewXpkgSource returns a new xpkg-backed resource source. The crdFS should
// contain extracted CRD YAML files from the package.
func NewXpkgSource(id, version string, crdFS afero.Fs) Source {
	return &xpkgSource{
		id:      id,
		version: version,
		crdFS:   crdFS,
	}
}

const maxCloneAttempts = 3

// gitSource is a resource source that fetches directly from git repositories.
type gitSource struct {
	gitRef       *v1alpha1.GitDependency
	cloner       git.Cloner
	authProvider git.AuthProvider
	sourceType   SourceType
	fs           afero.Fs
	commitSHA    string
}

func (g *gitSource) ID() string {
	id := fmt.Sprintf("git://%s", g.gitRef.Repository)
	if g.gitRef.Path != "" {
		id = fmt.Sprintf("%s/%s", id, g.gitRef.Path)
	}
	return id
}

func (g *gitSource) Version(ctx context.Context) (string, error) {
	if g.commitSHA != "" {
		return g.commitSHA, nil
	}

	if _, err := g.Resources(ctx); err != nil {
		return "", err
	}
	return g.commitSHA, nil
}

func (g *gitSource) Resources(ctx context.Context) (afero.Fs, error) {
	if g.fs != nil {
		return g.fs, nil
	}

	ref := g.normalizeRef(g.gitRef.Ref)

	var memFS billy.Filesystem
	var lastErr error

	for attempt := 1; attempt <= maxCloneAttempts; attempt++ {
		// When fetching several dependencies, another one failing cancels
		// the group's context; don't keep retrying a doomed fetch.
		if err := ctx.Err(); err != nil {
			return nil, errors.Wrap(err, "clone cancelled")
		}

		memFS = memfs.New()

		headRef, err := g.cloner.CloneRepository(
			memory.NewStorage(),
			memFS,
			g.authProvider,
			git.CloneOptions{
				Repo:    g.gitRef.Repository,
				RefName: ref,
				Path:    g.gitRef.Path,
			},
		)
		if err != nil {
			lastErr = errors.Wrapf(err, "clone attempt %d failed", attempt)
			continue
		}

		if headRef != nil {
			g.commitSHA = headRef.Hash().String()
		}

		if err := g.verifyClone(memFS, g.gitRef.Path); err != nil {
			lastErr = errors.Wrapf(err, "verification failed after attempt %d", attempt)
			continue
		}

		lastErr = nil
		break
	}

	if lastErr != nil {
		return nil, errors.Wrapf(lastErr, "failed to clone repository %s after %d attempts", g.gitRef.Repository, maxCloneAttempts)
	}

	resultFS := afero.NewMemMapFs()

	if err := filesystem.CopyFilesBetweenFs(afero.FromIOFS{FS: iofs.New(memFS)}, resultFS); err != nil {
		return nil, errors.Wrap(err, "failed to copy files from git repository")
	}

	g.fs = resultFS
	return g.fs, nil
}

func (g *gitSource) Type() SourceType {
	return g.sourceType
}

func (g *gitSource) normalizeRef(ref string) string {
	if ref == "" {
		return "refs/heads/main"
	}

	if git.CheckSHA1Hash(ref) {
		return ref
	}

	if len(ref) > 5 && ref[:5] == "refs/" {
		return ref
	}

	if _, err := semver.NewVersion(ref); err == nil {
		return "refs/tags/" + ref
	}

	return "refs/heads/" + ref
}

func (g *gitSource) verifyClone(fs billy.Filesystem, path string) error {
	files, err := fs.ReadDir(path)
	if err != nil {
		return errors.Wrapf(err, "cannot read cloned path %s", path)
	}

	if len(files) == 0 {
		return errors.Errorf("no files found in cloned path %s", path)
	}

	return nil
}

// NewGitSource returns a new git-backed resource source.
func NewGitSource(dep v1alpha1.Dependency, cloner git.Cloner, authProvider git.AuthProvider) Source {
	sourceType := SourceTypeCRD
	if dep.Type == v1alpha1.DependencyTypeK8s {
		sourceType = SourceTypeOpenAPI
	}

	return &gitSource{
		gitRef:       dep.Git,
		cloner:       cloner,
		authProvider: authProvider,
		sourceType:   sourceType,
	}
}

const (
	defaultHTTPTimeout = 1 * time.Minute
	maxHTTPSize        = 100 * 1024 * 1024
)

// httpSource is a resource source that fetches from HTTP/HTTPS URLs.
type httpSource struct {
	httpRef    *v1alpha1.HTTPDependency
	client     *http.Client
	sourceType SourceType
	fs         afero.Fs
}

func (h *httpSource) ID() string {
	return fmt.Sprintf("http://%s", h.httpRef.URL)
}

func (h *httpSource) Version(ctx context.Context) (string, error) {
	if h.fs != nil {
		return h.calculateHash()
	}

	if _, err := h.Resources(ctx); err != nil {
		return "", err
	}
	return h.calculateHash()
}

func (h *httpSource) Resources(ctx context.Context) (afero.Fs, error) {
	if h.fs != nil {
		return h.fs, nil
	}

	u, err := url.Parse(h.httpRef.URL)
	if err != nil {
		return nil, errors.Wrap(err, "invalid URL")
	}

	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.Errorf("unsupported URL scheme: %s", u.Scheme)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.httpRef.URL, nil)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create request")
	}

	resp, err := h.client.Do(req)
	if err != nil {
		return nil, errors.Wrap(err, "failed to fetch URL")
	}
	defer resp.Body.Close() //nolint:errcheck // nothing to do here

	if resp.StatusCode != http.StatusOK {
		return nil, errors.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	// An HTML page would otherwise fail later with a misleading YAML parse
	// error, so call it out here.
	if mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mediaType == "text/html" {
		return nil, htmlResponseError(u)
	}

	if resp.ContentLength > maxHTTPSize {
		return nil, errors.Errorf("content too large: %d bytes (max: %d)", resp.ContentLength, maxHTTPSize)
	}

	limitedReader := io.LimitReader(resp.Body, maxHTTPSize)
	content, err := io.ReadAll(limitedReader)
	if err != nil {
		return nil, errors.Wrap(err, "failed to read response body")
	}

	resultFS := afero.NewMemMapFs()
	filename := h.getFilename(u)

	if err := afero.WriteFile(resultFS, filename, content, 0o644); err != nil {
		return nil, errors.Wrap(err, "failed to write content to filesystem")
	}

	h.fs = resultFS
	return h.fs, nil
}

func (h *httpSource) Type() SourceType {
	return h.sourceType
}

func (h *httpSource) calculateHash() (string, error) {
	return calculateFilesystemHash(h.fs, h.sourceType)
}

func (h *httpSource) getFilename(u *url.URL) string {
	filename := path.Base(u.Path)

	if filename == "" || filename == "." || filename == "/" {
		switch {
		case strings.Contains(u.String(), "yaml") || strings.Contains(u.String(), "yml"):
			filename = "crd.yaml"
		case h.sourceType == SourceTypeOpenAPI:
			filename = "openapi.json"
		default:
			filename = "crd"
		}
	}

	return filename
}

func htmlResponseError(u *url.URL) error {
	if raw, ok := githubRawURL(u); ok {
		return errors.Errorf("%s returned an HTML page instead of a YAML or JSON file; use the raw file URL instead: %s", u, raw)
	}
	return errors.Errorf("%s returned an HTML page instead of a YAML or JSON file; use the URL of the raw file", u)
}

// githubRawURL maps a GitHub file view URL
// (https://github.com/<owner>/<repo>/blob/<ref>/<path>) to its
// raw.githubusercontent.com equivalent.
func githubRawURL(u *url.URL) (string, bool) {
	if u.Host != "github.com" && u.Host != "www.github.com" {
		return "", false
	}
	parts := strings.SplitN(strings.TrimPrefix(u.Path, "/"), "/", 4)
	if len(parts) < 4 || parts[2] != "blob" || parts[3] == "" {
		return "", false
	}
	return fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/%s", parts[0], parts[1], parts[3]), true
}

// NewHTTPSource returns a new HTTP-backed resource source.
func NewHTTPSource(dep v1alpha1.Dependency) Source {
	sourceType := SourceTypeCRD
	if dep.Type == v1alpha1.DependencyTypeK8s {
		sourceType = SourceTypeOpenAPI
	}

	return &httpSource{
		httpRef: dep.HTTP,
		client: &http.Client{
			Timeout: defaultHTTPTimeout,
		},
		sourceType: sourceType,
	}
}

// k8sOpenAPISource is a source for the OpenAPI specs of Kubernetes built-in
// APIs. The specs are taken from a shallow checkout of kubernetes/kubernetes
// at the requested version, limited to api/openapi-spec, which carries the
// complete spec set: every API group and version, not just a fixed list. The
// checkout is an implementation detail of Resources: the source keeps its
// k8s:// identity and its configured version, so schema lock entries don't
// change and comparing against the lock needs no network access.
type k8sOpenAPISource struct {
	k8sRef *v1alpha1.K8sDependency
	git    Source
}

func (k *k8sOpenAPISource) ID() string {
	return fmt.Sprintf("k8s://%s", k.k8sRef.Version)
}

func (k *k8sOpenAPISource) Version(_ context.Context) (string, error) {
	return k.k8sRef.Version, nil
}

func (k *k8sOpenAPISource) Resources(ctx context.Context) (afero.Fs, error) {
	return k.git.Resources(ctx)
}

func (k *k8sOpenAPISource) Type() SourceType {
	return SourceTypeOpenAPI
}

// NewK8sSource returns a source for Kubernetes built-in APIs.
func NewK8sSource(dep v1alpha1.Dependency) Source {
	return &k8sOpenAPISource{
		k8sRef: dep.K8s,
		git:    NewGitSource(k8sAsGitDependency(dep), &git.DefaultCloner{}, &git.HTTPSAuthProvider{}),
	}
}

// k8sAsGitDependency converts a k8s dependency to the git dependency its
// specs are fetched through. The dependency keeps its k8s type, so the git
// source treats the files as OpenAPI documents.
func k8sAsGitDependency(dep v1alpha1.Dependency) v1alpha1.Dependency {
	version := dep.K8s.Version
	if !strings.HasPrefix(version, "v") {
		version = "v" + version
	}
	return v1alpha1.Dependency{
		Type: v1alpha1.DependencyTypeK8s,
		K8s:  dep.K8s,
		Git: &v1alpha1.GitDependency{
			Repository: "https://github.com/kubernetes/kubernetes",
			Ref:        version,
			Path:       "api/openapi-spec",
		},
	}
}

// crossplaneSource is a source for the CRDs of the Crossplane core APIs at a
// given Crossplane version, e.g. Compositions and
// CompositeResourceDefinitions. The CRDs are taken from the /crds directory
// of the Crossplane image, which ships them for its init container. The
// image fetch is an implementation detail of Resources: the source keeps its
// crossplane:// identity and its configured version, so schema lock entries
// are stable and comparing against the lock needs no network access.
type crossplaneSource struct {
	version string
	// fetch fetches the image for ref. Tests inject a fake; the default
	// pulls from the registry with the default keychain.
	fetch func(ctx context.Context, ref name.Reference) (v1.Image, error)
}

func (c *crossplaneSource) ID() string {
	return fmt.Sprintf("crossplane://%s", c.version)
}

func (c *crossplaneSource) Version(_ context.Context) (string, error) {
	return c.version, nil
}

func (c *crossplaneSource) Resources(ctx context.Context) (afero.Fs, error) {
	repo := images.ToolImage(images.ToolCrossplane)
	ref, err := name.ParseReference(repo + ":" + c.version)
	if err != nil {
		return nil, errors.Wrapf(err, "invalid crossplane image reference %q", repo+":"+c.version)
	}

	img, err := c.fetch(ctx, ref)
	if err != nil {
		return nil, errors.Wrapf(err, "cannot fetch crossplane image %s", ref)
	}

	fs := afero.NewMemMapFs()
	if err := extractImageDir(img, "crds", fs); err != nil {
		return nil, errors.Wrapf(err, "cannot extract CRDs from crossplane image %s", ref)
	}

	return fs, nil
}

func (c *crossplaneSource) Type() SourceType {
	return SourceTypeCRD
}

// extractImageDir copies the regular yaml files directly under dir in the
// image's flattened filesystem into the root of to.
func extractImageDir(img v1.Image, dir string, to afero.Fs) error {
	tr := tar.NewReader(mutate.Extract(img))
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}

		cleaned := strings.TrimPrefix(path.Clean(hdr.Name), "/")
		// The Dir check below can't match an entry that traverses out of
		// the archive root, but reject such entries outright anyway.
		if !filepath.IsLocal(filepath.FromSlash(cleaned)) {
			continue
		}
		if hdr.Typeflag != tar.TypeReg || path.Dir(cleaned) != dir {
			continue
		}
		if ext := path.Ext(cleaned); ext != ".yaml" && ext != ".yml" {
			continue
		}

		bs, err := io.ReadAll(tr)
		if err != nil {
			return err
		}
		if err := afero.WriteFile(to, path.Base(cleaned), bs, 0o644); err != nil {
			return err
		}
	}
}

// NewCrossplaneSource returns a source for the Crossplane core APIs at the
// dependency's version.
func NewCrossplaneSource(dep v1alpha1.Dependency) Source {
	return &crossplaneSource{
		version: dep.Crossplane.Version,
		fetch: func(ctx context.Context, ref name.Reference) (v1.Image, error) {
			return remote.Image(ref, remote.WithContext(ctx), remote.WithAuthFromKeychain(authn.DefaultKeychain))
		},
	}
}
