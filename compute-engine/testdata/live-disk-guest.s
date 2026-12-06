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
    cmpb $0xfe, %al
    je read_memory
    xorb %ah, %ah
    # The BIOS writes the supplied value to LBA 8 using this sector buffer.
    movw %ax, 0x8000
    movb disk, %dl
    movw $packet, %si
    movb $0x43, %ah
    int $0x13
    jc failed
    movw $0x8200, packet+4
    movb disk, %dl
    movw $packet, %si
    movb $0x42, %ah
    int $0x13
    movw $0x8000, packet+4
    jc failed
    movw 0x8000, %ax
    cmpw %ax, 0x8200
    jne failed
    movb 0x8000, %bl
    movb %bl, last_write
    call emit
    jmp loop
read_memory:
    # Report the last successful write from RAM, without touching the disk.
    movb last_write, %bl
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
last_write:
    .byte 0
.balign 4
packet:
    .byte 0x10,0
    .word 1,0x8000,0
    .quad 8
.org 510
.word 0xaa55
