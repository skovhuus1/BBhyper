#!/bin/bash
set -euo pipefail

sudo apt-get update
sudo apt-get install -y --no-install-recommends binutils bubblewrap busybox-static cpio dosfstools e2fsprogs grub-pc-bin mtools ovmf python3-pil qemu-system-x86 qemu-utils squashfs-tools swtpm tesseract-ocr tesseract-ocr-eng xorriso zstd
