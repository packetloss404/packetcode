#!/usr/bin/env python3
"""Run the real OpenSSH worktree test in a disposable Linux container."""

import os
from pathlib import Path
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]

# The builder sees only this Dockerfile. No repository build context, user
# credentials or generated host keys are needed in the image.
IMAGE = r"""FROM golang:1.26.12-bookworm
RUN sed -i 's|http://deb.debian.org|https://deb.debian.org|g' /etc/apt/sources.list.d/debian.sources \
    && apt-get -o Acquire::Retries=2 update \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends openssh-server \
    && rm -f /etc/ssh/ssh_host_* \
    && mkdir -p /run/sshd \
    && useradd -m -s /bin/bash -p '*' pcverify
USER pcverify
WORKDIR /home/pcverify
"""

# The only input to the isolated container is the Linux test binary.
RUN = r"""set -eu
umask 077
cat > jobs.test
chmod 700 jobs.test
ssh-keygen -q -t ed25519 -N '' -f host
ssh-keygen -q -t ed25519 -N '' -f client
cat > sshd_config <<EOF
ListenAddress 127.0.0.1
Port 2222
HostKey $HOME/host
PidFile $HOME/sshd.pid
AllowUsers pcverify
AuthorizedKeysFile $HOME/client.pub
AuthenticationMethods publickey
PasswordAuthentication no
KbdInteractiveAuthentication no
PermitRootLogin no
DisableForwarding yes
Subsystem sftp internal-sftp
EOF
/usr/sbin/sshd -e -f "$HOME/sshd_config"
export PACKETCODE_TEST_SSH_PIN="$(ssh-keygen -lf host.pub | awk '{print $2}')"
mkdir -p "checkout/worker's files" nonrepo uploads
printf 'seed\n' > "checkout/worker's files/seed.txt"
git -C checkout init -q -b main
git -C checkout add .
git -C checkout -c user.name=Fixture -c user.email=fixture@example.invalid commit -qm seed
/usr/sbin/sshd -V
git --version
./jobs.test -test.list='^TestOpenSSHWorkspace$' | grep -qx TestOpenSSHWorkspace
exec ./jobs.test -test.v -test.timeout=120s -test.run='^TestOpenSSHWorkspace$'
"""


def main():
    image = subprocess.check_output(
        ["docker", "build", "--pull=false", "--quiet", "-"], input=IMAGE.encode()
    ).decode().strip()
    arch = subprocess.check_output(
        ["docker", "image", "inspect", "--format", "{{.Architecture}}", image],
        text=True,
    ).strip()
    with tempfile.TemporaryDirectory() as tmp:
        binary = Path(tmp) / "jobs.test"
        subprocess.run(
            ["go", "test", "-c", "-trimpath", "-tags=openssh", "-o", str(binary), "./internal/jobs"],
            env=dict(os.environ, GOOS="linux", GOARCH=arch, CGO_ENABLED="0"),
            cwd=ROOT,
            check=True,
        )
        with binary.open("rb") as stream:
            subprocess.run(
                ["docker", "run", "--rm", "--init", "--network=none", "-i", image, "sh", "-c", RUN],
                stdin=stream,
                check=True,
            )


if __name__ == "__main__":
    main()
