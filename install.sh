#!/bin/sh

set -eu

XP_CHANNEL=${XP_CHANNEL:-stable}
XP_VERSION=${XP_VERSION:-current}

os=$(uname -s)
arch=$(uname -m)
OS=${OS:-"${os}"}
ARCH=${ARCH:-"${arch}"}
OS_ARCH=""
COMPRESSED=${COMPRESSED:-"False"}
VERIFY_SHA=${VERIFY_SHA:-"False"}

BIN=${BIN:-crossplane}

# v2.3.0 was the first release from the crossplane/cli repository, whose
# artifacts go to the cli.crossplane.io bucket and uses the binary name
# "crossplane". Use the old releases.crossplane.io hostname and "crank" binary
# for older releases.

url_host="cli.crossplane.io"
bundle_name="crossplane-cli.tar.gz"

if [ "${XP_VERSION}" != "current" ]; then
	_ver=$(echo "${XP_VERSION}" | sed 's/^v//' | sed 's/-.*//')
	_major=$(echo "${_ver}" | cut -d. -f1)
	_minor=$(echo "${_ver}" | cut -d. -f2)

	if [ "${_major}" -lt 2 ] 2>/dev/null ||
		{ [ "${_major}" -eq 2 ] 2>/dev/null && [ "${_minor}" -lt 3 ] 2>/dev/null; }; then

		url_host="releases.crossplane.io"
		bundle_name="crank.tar.gz"
		BIN="crank"
	fi
fi

unsupported_arch() {
	os="$1"
	arch="$2"
	echo "Crossplane does not support $os / $arch at this time."
	exit 1
}

# verify_sha256 verifies that the given file matches the checksum in the
# .sha256 file, which contains only the 64-char checksum (no filename).
verify_sha256() {
	downloaded_file="$1"
	checksum_file="$2"
	if [ ! -f "$downloaded_file" ] || [ ! -f "$checksum_file" ]; then
		echo "SHA256 verification failed: missing downloaded file or checksum file."
		exit 1
	fi
	expected=$(tr -d '\n\r ' <"$checksum_file" | head -c 64)
	if [ -z "$expected" ] || [ ${#expected} -ne 64 ]; then
		echo "SHA256 verification failed: invalid checksum file."
		exit 1
	fi
	line="${expected}  ${downloaded_file}"
	if command -v sha256sum >/dev/null 2>&1; then
		echo "$line" | sha256sum --check
	elif command -v shasum >/dev/null 2>&1; then
		echo "$line" | shasum -a 256 --check
	else
		echo "SHA256 verification failed: need sha256sum or shasum."
		exit 1
	fi
}

case $OS in
CYGWIN* | MINGW64* | Windows*)
	if [ "$ARCH" = "x86_64" ]; then
		OS_ARCH=windows_amd64
		BIN="${BIN}.exe"
	else
		unsupported_arch "$OS" "$ARCH"
	fi
	;;
Darwin)
	case $ARCH in
	x86_64 | amd64)
		OS_ARCH=darwin_amd64
		;;
	arm64)
		OS_ARCH=darwin_arm64
		;;
	*)
		unsupported_arch "$OS" "$ARCH"
		;;
	esac
	;;
Linux)
	case $ARCH in
	x86_64 | amd64)
		OS_ARCH=linux_amd64
		;;
	arm64 | aarch64)
		OS_ARCH=linux_arm64
		;;
	*)
		unsupported_arch "$OS" "$ARCH"
		;;
	esac
	;;
*)
	unsupported_arch "$OS" "$ARCH"
	;;
esac

_compr=$(echo "$COMPRESSED" | tr '[:upper:]' '[:lower:]')
_verify=$(echo "$VERIFY_SHA" | tr '[:upper:]' '[:lower:]')

if [ "${_compr}" = "true" ]; then
	url_dir="bundle"
	url_file="${bundle_name}"
	url_error="a compressed file for "
else
	url_dir="bin"
	url_file="${BIN}"
	url_error=""
fi

url="https://${url_host}/${XP_CHANNEL}/${XP_VERSION}/${url_dir}/${OS_ARCH}/${url_file}"

if ! curl -sfL "${url}" -o "${url_file}"; then
	echo "Failed to download Crossplane CLI. Please make sure ${url_error}version ${XP_VERSION} exists on channel ${XP_CHANNEL}."
	exit 1
fi

if [ "${_verify}" = "true" ]; then
	url_sha256="${url_file}.sha256"
	if ! curl -sfL "${url}.sha256" -o "${url_sha256}"; then
		echo "Failed to download ${url_sha256} for verification."
		exit 1
	fi
	verify_sha256 "${url_file}" "${url_sha256}"
fi

if [ "${_compr}" = "true" ]; then
	if ! tar xzf "${url_file}"; then
		echo "Failed to unpack the Crossplane CLI compressed file."
		exit 1
	fi
	if [ "${_verify}" = "true" ]; then
		# Verify the extracted binary, then remove tarball and all .sha256 files
		verify_sha256 "${BIN}" "${BIN}.sha256"
		rm -f "${BIN}.sha256" "${url_file}.sha256" "${url_file}"
	else
		rm -f "${BIN}.sha256" "${url_file}"
	fi
else
	if [ "${_verify}" = "true" ]; then
		rm -f "${url_file}.sha256"
	fi
fi

if [ "${BIN}" != "crossplane" ]; then
	if ! mv "${BIN}" crossplane; then
		echo "Failed to rename the Crossplane CLI binary: \"${BIN}\"."
		exit 1
	fi
fi

chmod +x crossplane

echo "crossplane CLI downloaded successfully! Run the following commands to finish installing it:"
echo
echo sudo mv crossplane /usr/local/bin
echo crossplane --help
echo
echo "Visit https://crossplane.io to get started. 🚀"
printf "Have a nice day! 👋\n"
