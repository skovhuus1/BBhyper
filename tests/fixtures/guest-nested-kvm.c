#include <fcntl.h>
#include <linux/kvm.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/ioctl.h>
#include <sys/mman.h>

static void check(int good, const char *step)
{
    if (!good) {
        fprintf(stderr, "Nested KVM check failed: %s\n", step);
        exit(EXIT_FAILURE);
    }
}

int main(void)
{
    int kvm = open("/dev/kvm", O_RDWR | O_CLOEXEC);
    check(kvm >= 0, "open /dev/kvm");
    check(ioctl(kvm, KVM_GET_API_VERSION, 0) == KVM_API_VERSION, "KVM API version");
    int vm = ioctl(kvm, KVM_CREATE_VM, 0);
    check(vm >= 0, "create inner VM");
    if (ioctl(kvm, KVM_CHECK_EXTENSION, KVM_CAP_SET_TSS_ADDR) > 0) {
        check(ioctl(vm, KVM_SET_TSS_ADDR, 0xfffbd000ul) == 0, "set inner TSS address");
    }
    unsigned char *ram = mmap(NULL, 4096, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
    check(ram != MAP_FAILED, "map inner guest memory");
    /* mov al, 0x5a; out 0xe9, al; hlt */
    const unsigned char code[] = {0xb0, 0x5a, 0xe6, 0xe9, 0xf4};
    memcpy(ram, code, sizeof(code));
    struct kvm_userspace_memory_region region = {
        .slot = 0, .guest_phys_addr = 0, .memory_size = 4096, .userspace_addr = (uintptr_t)ram,
    };
    check(ioctl(vm, KVM_SET_USER_MEMORY_REGION, &region) == 0, "register inner memory");
    int vcpu = ioctl(vm, KVM_CREATE_VCPU, 0);
    check(vcpu >= 0, "create inner vCPU");
    int size = ioctl(kvm, KVM_GET_VCPU_MMAP_SIZE, 0);
    check(size >= (int)sizeof(struct kvm_run), "read shared KVM run size");
    struct kvm_run *run = mmap(NULL, (size_t)size, PROT_READ | PROT_WRITE, MAP_SHARED, vcpu, 0);
    check(run != MAP_FAILED, "map shared KVM run state");
    struct kvm_sregs sregs;
    check(ioctl(vcpu, KVM_GET_SREGS, &sregs) == 0, "read inner segment registers");
    sregs.cs.base = 0;
    sregs.cs.selector = 0;
    check(ioctl(vcpu, KVM_SET_SREGS, &sregs) == 0, "set inner real-mode CS");
    struct kvm_regs regs = { .rip = 0, .rflags = 2 };
    check(ioctl(vcpu, KVM_SET_REGS, &regs) == 0, "set inner reset registers");
    check(ioctl(vcpu, KVM_RUN, 0) == 0, "execute inner guest");
    check(run->exit_reason == KVM_EXIT_IO && run->io.direction == KVM_EXIT_IO_OUT &&
          run->io.port == 0xe9 && run->io.size == 1 && run->io.count == 1 &&
          run->io.data_offset < (uint64_t)size &&
          ((unsigned char *)run)[run->io.data_offset] == 0x5a, "read inner guest output");
    check(ioctl(vcpu, KVM_RUN, 0) == 0 && run->exit_reason == KVM_EXIT_HLT, "halt inner guest");
    return EXIT_SUCCESS;
}
