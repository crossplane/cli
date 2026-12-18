#!/usr/bin/env bash
# nix.sh - Run Nix commands via Docker without installing Nix locally.
#
# Usage: ./nix.sh <command>
#
# Run './nix.sh flake show' for available apps and packages, or see flake.nix.
# Examples: ./nix.sh run .#test, ./nix.sh build, ./nix.sh develop
#
# The first run downloads dependencies into /nix/store (cached in a Docker
# volume). Subsequent runs reuse the cache. To reset: docker volume rm crossplane-cli-nix
#
# Runs can be concurrent (e.g. from different git worktrees). They share the Nix
# store but each uses its own Docker data root, so kind node images are cached
# per slot (/nix/docker, /nix/docker-1, ...) and may be pulled again in slot 1+.

set -e

# When NIX_SH_CONTAINER is set, we're running inside the Docker container.
# This script re-executes itself inside the container to avoid sh -c quoting.

if [ "${NIX_SH_CONTAINER:-}" = "1" ]; then
	# Install tools this entrypoint script needs. It needs Docker to setup
	# Docker in Docker for E2E tests, rsync to copy build the build result
	# (cp doesn't work well on MacOS volumes), and flock to claim a Docker data
	# root below. Installed packages persist across runs thanks to the
	# crossplane-cli-nix volume.
	if ! command -v docker &>/dev/null || ! command -v rsync &>/dev/null || ! command -v flock &>/dev/null; then
		nix-env -iA nixpkgs.docker nixpkgs.rsync nixpkgs.util-linux
	fi

	# Start the Docker daemon, storing its data in the crossplane-cli-nix volume
	# for persistence across container runs. This gives us a consistent Docker
	# environment with cached images (e.g., kind node images). A Docker data
	# root can only be used by one daemon at a time, so concurrent runs (e.g.
	# from different worktrees) each claim the first free slot. The lock is
	# held on fd 9 until this container exits, so it can't go stale. Slot 0 is
	# /nix/docker; others are /nix/docker-<n>. Run dockerd from / so its
	# children don't use the bind-mounted checkout as their working directory;
	# a crashing child would otherwise leave a core file there.
	mkdir -p /nix/docker-locks
	slot=0
	while :; do
		exec 9>"/nix/docker-locks/${slot}"
		flock -n 9 && break
		slot=$((slot + 1))
	done
	data_root=/nix/docker
	if [ "${slot}" -gt 0 ]; then
		data_root="/nix/docker-${slot}"
	fi
	echo "nix.sh: using Docker data root ${data_root}" >&2
	(cd / && exec dockerd --data-root="${data_root}" >/tmp/dockerd.log 2>&1 9>&-) &

	attempts=0
	until docker info >/dev/null 2>&1; do
		sleep 1
		attempts=$((attempts + 1))
		if [ ${attempts} -gt 30 ]; then
			echo "Docker failed to start. Logs:"
			cat /tmp/dockerd.log
			exit 1
		fi
	done

	# The container runs as root, but the bind-mounted /crossplane-cli is owned
	# by the host user. Git refuses to operate in directories owned by other
	# users.
	git config --global --add safe.directory /crossplane-cli
	# In a worktree, git also checks the ownership of the mounted worktree
	# and git directories, which are mounted at their host paths.
	if [ -n "${WORKTREE_DIR:-}" ]; then
		git config --global --add safe.directory /crossplane-cli/.git
		git config --global --add safe.directory "${WORKTREE_DIR}"
		git config --global --add safe.directory "${WORKTREE_GIT_DIR}"
		git config --global --add safe.directory "${WORKTREE_COMMON_DIR}"
	fi

	# Record the current time. After nix runs, we'll find files newer than this
	# marker and chown them to the host user.
	marker=$(mktemp)

	# If result (i.e. the build output) is a directory, remove it so nix build can
	# create its symlink. We only remove directories, not symlinks (which might be
	# from a host Nix install).
	if [ -d result ] && [ ! -L result ]; then
		rm -rf result
	fi

	nix "${@}"

	# Nix build makes result/ a symlink to a directory in the Nix store. That
	# directory only exists inside the container, but it creates the symlink in
	# /crossplane-cli, which is shared with the host. We use this rsync trick to
	# make result/ a directory of regular files.
	if [ -L result ] && readlink result | grep -q '^/nix/store/' && [ -e result ]; then
		rsync -rL --chmod=u+w result/ result.tmp
		rm result
		mv result.tmp result
	fi

	# Fix ownership of any files nix created or modified. The container runs as
	# root, so without this, generated files would be root-owned on the host.
	# Using -newer is surgical - we only chown files touched during this run.
	# In a worktree this also covers the shared git directory, which git
	# commands run by nix may have written to.
	# The docs checkout (see DOCS_DIR below) is covered too.
	find /crossplane-cli "${WORKTREE_COMMON_DIR:-/crossplane-cli}" "${DOCS_DIR:-/crossplane-cli}" -newer "${marker}" -exec chown "${HOST_UID}:${HOST_GID}" {} + 2>/dev/null || true
	rm -f "${marker}"

	exit 0
fi

# When running on the host, launch a Docker container and re-execute this
# script inside it.

# Nix configuration, equivalent to /etc/nix/nix.conf.
NIX_CONFIG="
# Flakes are Nix's modern project format - a flake.nix file plus a flake.lock
# that pins all dependencies. This is still marked 'experimental' but is stable
# and widely used.
experimental-features = nix-command flakes

# Build multiple derivations in parallel. A derivation is Nix's build unit,
# like a Makefile target. 'auto' uses one job per CPU core.
max-jobs = auto

# Sandbox builds to prevent access to undeclared dependencies. Requires --privileged.
sandbox = true

# Cachix is a binary cache service. Our GitHub Actions CI pushes there, so if CI
# has recently built the commit you're on Nix will download stuff instead of
# rebuilding it locally.
extra-substituters = https://crossplane.cachix.org
extra-trusted-public-keys = crossplane.cachix.org-1:NJluVUN9TX0rY/zAxHYaT19Y5ik4ELH4uFuxje+62d4=
"

# On macOS with ARM64, Docker's Linux VM can reject Nix's seccomp BPF syscall filter with
# EINVAL when setting up the build sandbox.
if [ "$(uname -s)" = "Darwin" ]; then
	NIX_CONFIG="${NIX_CONFIG}
filter-syscalls = false
"
fi

# Only allocate a TTY if stdout is a terminal. TTY mode corrupts binary
# output. The -i flag keeps stdin open for interactive commands like 'nix
# develop'.
INTERACTIVE_FLAGS=""
if [ -t 1 ]; then
	INTERACTIVE_FLAGS="-it"
fi

# In a linked git worktree, .git is a file pointing at the main checkout's
# .git directory, which isn't visible inside the container. Mount that
# directory at its host path and overlay a .git file with an absolute gitdir
# so git (and Nix's flake evaluation) can resolve the repository.
WORKTREE_FLAGS=()
if [ -f .git ]; then
	worktree_dir=$(pwd -P)
	git_dir=$(git rev-parse --absolute-git-dir)
	git_common_dir=$(cd "$(git rev-parse --git-common-dir)" && pwd -P)
	git_file=$(mktemp "${git_dir}/nix-sh-gitdir.XXXXXX")
	trap 'rm -f "${git_file}"' EXIT
	echo "gitdir: ${git_dir}" >"${git_file}"
	WORKTREE_FLAGS=(-e "WORKTREE_DIR=${worktree_dir}" -e "WORKTREE_GIT_DIR=${git_dir}" -e "WORKTREE_COMMON_DIR=${git_common_dir}" -v "${worktree_dir}:${worktree_dir}" -v "${git_common_dir}:${git_common_dir}" -v "${git_file}:/crossplane-cli/.git:ro")
fi

# The docs-lint app can lint against an existing crossplane/docs checkout named
# by DOCS_DIR. Mount it at its host path and pass the absolute path through, so
# the app finds it inside the container. It's read-write because the app
# generates the command reference into it.
DOCS_FLAGS=()
if [ -n "${DOCS_DIR:-}" ]; then
	if [ ! -d "${DOCS_DIR}" ]; then
		echo "nix.sh: DOCS_DIR is not a directory: ${DOCS_DIR}" >&2
		exit 1
	fi
	docs_dir=$(cd "${DOCS_DIR}" && pwd -P)
	DOCS_FLAGS=(-e "DOCS_DIR=${docs_dir}" -v "${docs_dir}:${docs_dir}")
fi

# Pass through a custom CA bundle (e.g. for corporate TLS-inspecting proxies)
# when NIX_SSL_CERT_FILE or SSL_CERT_FILE points to a regular file on the host.
SSL_CERT_FLAGS=()
cert_file="${NIX_SSL_CERT_FILE:-${SSL_CERT_FILE:-}}"
if [ -n "${cert_file}" ] && [ -f "${cert_file}" ]; then
	SSL_CERT_FLAGS=(
		-v "${cert_file}:/etc/ssl/certs/custom-ca-bundle.crt:ro"
		-e "NIX_SSL_CERT_FILE=/etc/ssl/certs/custom-ca-bundle.crt"
		-e "SSL_CERT_FILE=/etc/ssl/certs/custom-ca-bundle.crt"
		-e "GIT_SSL_CAINFO=/etc/ssl/certs/custom-ca-bundle.crt"
	)
fi

# Run with --privileged for Docker-in-Docker (required for kind clusters).
docker run --rm --privileged --cgroupns=host ${INTERACTIVE_FLAGS} \
	-v "$(pwd):/crossplane-cli" \
	-v "crossplane-cli-nix:/nix" \
	${WORKTREE_FLAGS[@]+"${WORKTREE_FLAGS[@]}"} \
	${DOCS_FLAGS[@]+"${DOCS_FLAGS[@]}"} \
	${SSL_CERT_FLAGS[@]+"${SSL_CERT_FLAGS[@]}"} \
	-w /crossplane-cli \
	-e "NIX_SH_CONTAINER=1" \
	-e "NIX_CONFIG=${NIX_CONFIG}" \
	-e "GOMODCACHE=/nix/go-mod-cache" \
	-e "GOCACHE=/nix/go-build-cache" \
	-e "HOST_UID=$(id -u)" \
	-e "HOST_GID=$(id -g)" \
	-e "TERM=${TERM:-xterm}" \
	nixos/nix \
	/crossplane-cli/nix.sh "${@}"
