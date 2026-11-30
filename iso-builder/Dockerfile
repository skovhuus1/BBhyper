FROM debian:trixie-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends \
       ca-certificates debian-archive-keyring debootstrap dosfstools live-build \
       grub-efi-amd64-bin isolinux squashfs-tools syslinux-common xorriso \
    && rm -rf /var/lib/apt/lists/*
ENTRYPOINT ["/bin/bash", "/src/iso-builder/build.sh", "/appliance", "/output"]
