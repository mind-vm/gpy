# A virtual machine with a real amd64 kernel, for tests of what the kernel
# does: running amd64 programs in Docker on another processor translates them
# and leaves out the system call filter. Everything is emulated, so it is slow.
#
#   docker run --rm -v DIR:/tests:ro IMAGE [arguments of the tests]
#
# runs DIR/gpy.test in the machine.
FROM --platform=linux/amd64 alpine:3.22 AS guest
RUN apk add --no-cache linux-virt busybox-static
RUN mkdir -p /out/bin && cp /boot/vmlinuz-virt /out/vmlinuz && cp /bin/busybox.static /out/bin/busybox

FROM alpine:3.22
RUN apk add --no-cache qemu-system-x86_64 cpio
COPY --from=guest /out /guest
COPY init run.sh /guest/
ENTRYPOINT ["sh", "/guest/run.sh"]
