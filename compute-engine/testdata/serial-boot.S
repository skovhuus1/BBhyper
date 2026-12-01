/* A freestanding BIOS boot probe. It repeatedly sends BBH! and responds to ? on COM1. */
.code16
.section .text
entry:
    cli
    xorw %ax, %ax
    movw %ax, %ds
    movw $0x3fb, %dx
    movb $0x80, %al
    outb %al, %dx       /* Enable the baud-rate divisor latch. */
    movw $0x3f8, %dx
    movb $1, %al
    outb %al, %dx
    incw %dx
    xorb %al, %al
    outb %al, %dx       /* Divisor 1 selects 115200 baud. */
    movw $0x3fb, %dx
    movb $3, %al
    outb %al, %dx       /* 8 data bits, no parity, 1 stop bit. */
    movl $0x21484242, %ebx
send:
    movw $0x3fd, %dx
wait_for_transmitter:
    inb %dx, %al
    testb $0x20, %al
    jz wait_for_transmitter
    movw $0x3f8, %dx
    movb %bl, %al
    outb %al, %dx
    rorl $8, %ebx
    movw $0x3fd, %dx
    inb %dx, %al
    testb $1, %al
    jz send
    movw $0x3f8, %dx
    inb %dx, %al
    cmpb $'?', %al
    jne send
    movw $(0x7c00 + reply - entry), %si
send_reply:
    movb (%si), %cl
    testb %cl, %cl
    jz send
    movw $0x3fd, %dx
wait_for_reply:
    inb %dx, %al
    testb $0x20, %al
    jz wait_for_reply
    movw $0x3f8, %dx
    movb %cl, %al
    outb %al, %dx
    incw %si
    jmp send_reply
reply:
    .asciz "BBHYPER-SERIAL-INPUT-OK"
.org 510
.word 0xaa55
.org 2048
