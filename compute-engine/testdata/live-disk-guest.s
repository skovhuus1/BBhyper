.code16
.global _start
_start:
    cli
    xorw %ax, %ax
    movw %ax, %ds
    movw %ax, %es
    movw %ax, %ss
    movw $0x7c00, %sp
    sti
    movb %dl, disk
    # Configure COM1 so the host can send and acknowledge one write at a time.
    movw $0x3f9, %dx
    xorb %al, %al
    outb %al, %dx
    movw $0x3fb, %dx
    movb $0x80, %al
    outb %al, %dx
    movw $0x3f8, %dx
    movb $0x01, %al
    outb %al, %dx
    movw $0x3f9, %dx
    xorb %al, %al
    outb %al, %dx
    movw $0x3fb, %dx
    movb $0x03, %al
    outb %al, %dx
    movb $0x42, %bl
    call emit
loop:
    movw $0x3fd, %dx
    inb %dx, %al
    testb $0x01, %al
    jz loop
    movw $0x3f8, %dx
    inb %dx, %al
    .ifdef BBH_CHECKPOINT
    # Independent CPU, RAM, NIC, disk and UART scratch register samples.
    cmpb $0x7f, %al
    jne checkpoint_write
    movw %di, %bx
    call emit
    movb 0x8800, %bl
    call emit
    movl $0x8000283c, %eax
    movw $0xcf8, %dx
    outl %eax, %dx
    movw $0xcfc, %dx
    inb %dx, %al
    movb %al, %bl
    call emit
    movb $0, 0x8000
    movw $packet, %si
    movb disk, %dl
    movb $0x42, %ah
    int $0x13
    jc failed
    movb 0x8000, %bl
    call emit
    movw $0x3ff, %dx
    inb %dx, %al
    movb %al, %bl
    call emit
    jmp loop
checkpoint_write:
    # Each 0x70..0x74 command changes only one observed component.
    cmpb $0x70, %al
    jne not_cpu
    movw $9, %di
    jmp acknowledge
not_cpu:
    cmpb $0x71, %al
    jne not_ram
    movb $9, 0x8800
    jmp acknowledge
not_ram:
    cmpb $0x72, %al
    jne not_nic
    movb $9, %al
    call set_nic
    jmp acknowledge
not_nic:
    cmpb $0x73, %al
    jne not_disk
    movw $9, %ax
    movb disk, %dl
    jmp write_only_disk
not_disk:
    cmpb $0x74, %al
    jne write_all
    movw $0x3ff, %dx
    movb $9, %al
    outb %al, %dx
acknowledge:
    movb $9, %bl
    call emit
    jmp loop
write_all:
    movw $0x3ff, %dx
    outb %al, %dx
    movb %al, 0x8800
    call set_nic
    jmp continue_write
set_nic:
    pushw %ax
    movl $0x8000283c, %eax
    movw $0xcf8, %dx
    outl %eax, %dx
    movw $0xcfc, %dx
    popw %ax
    outb %al, %dx
    ret
continue_write:
    .endif
    xorb %ah, %ah
    movb disk, %dl
    # Bit 7 selects the other drive in the two-disk test guest.
    testb $0x80, %al
    jz write_sector
    xorb $1, %dl
    andb $0x7f, %al
write_sector:
    # The BIOS writes the supplied value to LBA 8 using this sector buffer.
    .ifdef BBH_CHECKPOINT
    movw %ax, %di
write_only_disk:
    .endif
    movw %ax, 0x8000
    movw $packet, %si
    movb $0x43, %ah
    int $0x13
    jc failed
    movb 0x8000, %bl
    call emit
    jmp loop
failed:
    movb $0xff, %bl
    call emit
    jmp loop
emit:
    movw $0x3fd, %dx
    inb %dx, %al
    testb $0x20, %al
    jz emit
    movw $0x3f8, %dx
    movb %bl, %al
    outb %al, %dx
    ret
disk:
    .byte 0
.balign 4
packet:
    .byte 0x10,0
    .word 1,0x8000,0
    .quad 8
.org 510
.word 0xaa55
