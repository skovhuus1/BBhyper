FROM debian:trixie-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends \
       ca-certificates debian-archive-keyring debootstrap dosfstools live-build \
       fonts-dejavu-core grub-efi-amd64-bin isolinux python3-pil squashfs-tools syslinux-common user-setup xorriso \
    && rm -rf /var/lib/apt/lists/*
ENTRYPOINT ["/bin/bash", "/src/iso-builder/build.sh", "/appliance", "/output"]
