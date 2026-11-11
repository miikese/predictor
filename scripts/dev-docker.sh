#!/bin/sh

set -eu

docker_bin="${HOME}/.local/bin/dockerd-rootless.sh"
local_bin="${HOME}/.local/bin"
data_dir="${HOME}/.local/share/betpredictor-docker"
runtime_dir="${HOME}/.local/run/betpredictor-docker"
state_dir="${runtime_dir}/rootlesskit"
socket_path="${runtime_dir}/docker.sock"
pid_file="${runtime_dir}/dockerd.pid"
log_file="${data_dir}/dockerd.log"
context_name="betpredictor-rootless"

if [ ! -x "${docker_bin}" ]; then
    echo "Missing executable: ${docker_bin}" >&2
    exit 1
fi

if [ ! -x "${local_bin}/rootlesskit" ]; then
    echo "Missing executable: ${local_bin}/rootlesskit" >&2
    exit 1
fi

mkdir -p "${data_dir}" "${runtime_dir}"
chmod 700 "${data_dir}" "${runtime_dir}"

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
