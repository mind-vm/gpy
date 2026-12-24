#!/bin/sh
# Puts the tests into a file system for the machine and starts it.
set -e
mkdir -p /root-fs/bin /root-fs/tests
cp /guest/bin/busybox /root-fs/bin/
cp /guest/init /root-fs/init
chmod +x /root-fs/init
cp -r /tests/. /root-fs/tests/
echo "$@" > /root-fs/args
(cd /root-fs && find . | cpio -o -H newc 2>/dev/null) > /initrd
qemu-system-x86_64 -machine q35 -cpu max -smp 2 -m 2048 -nographic -no-reboot -net none \
	-kernel /guest/vmlinuz -initrd /initrd -append "console=ttyS0 quiet panic=-1" </dev/null | tr -d '\r' | tee /log
grep -q "^exit code of the tests: 0$" /log
