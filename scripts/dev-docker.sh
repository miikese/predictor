#!/bin/sh

set -eu

rootlesskit_version="2.3.5"
docker_version="28.2.2"
compose_version="2.40.3"

local_bin="${HOME}/.local/bin"
cli_plugins_dir="${HOME}/.docker/cli-plugins"
cache_dir="${HOME}/.cache/betpredictor-docker"
data_dir="${HOME}/.local/share/betpredictor-docker"
runtime_dir="${HOME}/.local/run/betpredictor-docker"
state_dir="${runtime_dir}/rootlesskit"
socket_path="${runtime_dir}/docker.sock"
pid_file="${runtime_dir}/dockerd.pid"
log_file="${data_dir}/dockerd.log"
context_name="betpredictor-rootless"
docker_bin="${local_bin}/dockerd-rootless.sh"
compose_bin="${cli_plugins_dir}/docker-compose"

die() {
    echo "$*" >&2
    exit 1
}

download() {
    url=$1
    destination=$2
    expected_checksum=$3
    temporary_file="${destination}.download"

    echo "Downloading ${url}"
    curl --fail --location --retry 3 --silent --show-error \
        "${url}" --output "${temporary_file}"

    actual_checksum=$(sha256sum "${temporary_file}" | awk '{print $1}')
    if [ "${actual_checksum}" != "${expected_checksum}" ]; then
        rm -f "${temporary_file}"
        die "Checksum verification failed for ${url}"
    fi

    mv "${temporary_file}" "${destination}"
}

require_command() {
    command -v "$1" >/dev/null 2>&1 || die "Required command is missing: $1"
}

case "$(uname -m)" in
    x86_64|amd64)
        release_arch="x86_64"
        rootlesskit_checksum="118208e25becd144ee7317c172fc9decce7b16174d5c1bbf80f1d1d0eacc6b5f"
        compose_checksum="dba9d98e1ba5bfe11d88c99b9bd32fc4a0624a30fafe68eea34d61a3e42fd372"
        ;;
    aarch64|arm64)
        release_arch="aarch64"
        rootlesskit_checksum="478c14c3195bf989cd9a8e6bd129d227d5d88f1c11418967ffdc84a0072cc7a2"
        compose_checksum="d26373b19e89160546d15407516cc59f453030d9bc5b43ba7faf16f7b4980137"
        ;;
    *)
        die "Unsupported architecture: $(uname -m)"
        ;;
esac

require_command docker
require_command curl
require_command sha256sum
require_command awk
require_command tar

mkdir -p "${local_bin}" "${cli_plugins_dir}" "${cache_dir}"
chmod 700 "${local_bin}" "${cli_plugins_dir}" "${cache_dir}"

if ! docker compose version >/dev/null 2>&1; then
    download \
        "https://github.com/docker/compose/releases/download/v${compose_version}/docker-compose-linux-${release_arch}" \
        "${compose_bin}" \
        "${compose_checksum}"
    chmod 700 "${compose_bin}"
fi

docker compose version >/dev/null 2>&1 || die "Docker Compose installation failed"

# A usable system daemon is preferable to a project-specific rootless daemon.
if docker --context default info >/dev/null 2>&1; then
    docker context use default >/dev/null
    echo "Plain Docker is available; rootless Docker setup was skipped."
    docker compose version
    exit 0
fi

if [ ! -x "${local_bin}/rootlesskit" ]; then
    rootlesskit_archive="${cache_dir}/rootlesskit-${rootlesskit_version}-${release_arch}.tar.gz"
    download \
        "https://github.com/rootless-containers/rootlesskit/releases/download/v${rootlesskit_version}/rootlesskit-${release_arch}.tar.gz" \
        "${rootlesskit_archive}" \
        "${rootlesskit_checksum}"
    tar -xzf "${rootlesskit_archive}" -C "${local_bin}"
    chmod 700 "${local_bin}/rootlesskit" "${local_bin}/rootlesskit-docker-proxy"
fi

if [ ! -x "${docker_bin}" ]; then
    download \
        "https://raw.githubusercontent.com/moby/moby/v${docker_version}/contrib/dockerd-rootless.sh" \
        "${docker_bin}" \
        "5a4fcf228be8e5d2fd6c0676c858372a2afb95144675d02f215301272c344f65"
    chmod 700 "${docker_bin}"
fi

mkdir -p "${data_dir}" "${runtime_dir}" "${state_dir}"
chmod 700 "${data_dir}" "${runtime_dir}" "${state_dir}"

socket_url="unix://${socket_path}"

if docker --host "${socket_url}" info >/dev/null 2>&1; then
    echo "Rootless Docker is already running at ${socket_url}"
    exit 0
fi

if [ -f "${pid_file}" ]; then
    old_pid=$(cat "${pid_file}")
    if [ -n "${old_pid}" ] && kill -0 "${old_pid}" 2>/dev/null; then
        echo "A rootless Docker process (${old_pid}) is running but is not ready." >&2
        echo "Inspect ${log_file}" >&2
        exit 1
    fi
    rm -f "${pid_file}" "${socket_path}"
fi

if docker context inspect "${context_name}" >/dev/null 2>&1; then
    docker context update "${context_name}" --docker "host=${socket_url}" >/dev/null
else
    docker context create "${context_name}" --docker "host=${socket_url}" >/dev/null
fi
docker context use "${context_name}" >/dev/null

PATH="${local_bin}:${PATH}" \
XDG_RUNTIME_DIR="${runtime_dir}" \
DOCKERD_ROOTLESS_ROOTLESSKIT_STATE_DIR="${state_dir}" \
nohup "${docker_bin}" \
    --data-root "${data_dir}" \
    --host "${socket_url}" \
    >"${log_file}" 2>&1 &
daemon_pid=$!
printf '%s\n' "${daemon_pid}" >"${pid_file}"

attempt=0
while [ "${attempt}" -lt 30 ]; do
    if docker --host "${socket_url}" info >/dev/null 2>&1; then
        echo "Rootless Docker started (PID ${daemon_pid})."
        echo "Socket: ${socket_url}"
        echo "Data: ${data_dir}"
        echo "Log: ${log_file}"
        docker compose version
        exit 0
    fi
    if ! kill -0 "${daemon_pid}" 2>/dev/null; then
        echo "Rootless Docker exited before becoming ready. Inspect ${log_file}" >&2
        exit 1
    fi
    sleep 1
    attempt=$((attempt + 1))
done

echo "Rootless Docker did not become ready within 30 seconds. Inspect ${log_file}" >&2
exit 1
