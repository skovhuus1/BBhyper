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
    # Return independent CPU, RAM, NIC config and on-disk samples.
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
    jmp loop
checkpoint_write:
    movb %al, 0x8800
    pushw %ax
    movl $0x8000283c, %eax
    movw $0xcf8, %dx
    outl %eax, %dx
    movw $0xcfc, %dx
    popw %ax
    outb %al, %dx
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
