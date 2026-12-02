#define _GNU_SOURCE
#include <fcntl.h>
#include <inttypes.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <termios.h>
#include <time.h>
#include <unistd.h>

static void check(bool passed, const char *operation)
{
    if (!passed) {
        perror(operation);
        _exit(EXIT_FAILURE);
    }
}

static uint64_t nanoseconds(void)
{
    struct timespec value;
    check(clock_gettime(CLOCK_MONOTONIC, &value) == 0, "clock_gettime");
    return (uint64_t)value.tv_sec * 1000000000 + (uint64_t)value.tv_nsec;
}

static void measure(int serial, int disk, void *buffer, char command)
{
    bool writing = command == 'W' || command == 'w';
    bool bandwidth = command == 'W' || command == 'R';
    size_t block = bandwidth ? 256 * 1024 : 4096;
    unsigned operations = bandwidth ? 32 : 128;
    if (writing) {
        memset(buffer, 0x5a, block);
    }
    uint64_t start = nanoseconds();
    for (unsigned index = 0; index < operations; index++) {
        off_t offset = 64 * 1024 * 1024 + (off_t)(index * block);
        ssize_t transferred = writing ? pwrite(disk, buffer, block, offset) : pread(disk, buffer, block, offset);
        check(transferred == (ssize_t)block, writing ? "direct disk write" : "direct disk read");
    }
    uint64_t elapsed = nanoseconds() - start;
    dprintf(serial, "BBHYPER_DISK_IO %c %u %zu %" PRIu64 "\n", command, operations, operations * block, elapsed);
}

int main(void)
{
    int serial = open("/dev/ttyS0", O_RDWR | O_NOCTTY | O_CLOEXEC);
    check(serial >= 0, "open serial");
    struct termios mode;
    check(tcgetattr(serial, &mode) == 0, "tcgetattr");
    cfmakeraw(&mode);
    check(tcsetattr(serial, TCSANOW, &mode) == 0, "tcsetattr");
    int disk = open("/dev/vda", O_RDWR | O_DIRECT | O_CLOEXEC);
    check(disk >= 0, "open disk");
    void *buffer;
    int err = posix_memalign(&buffer, 4096, 256 * 1024);
    if (err) {
        return EXIT_FAILURE;
    }
    dprintf(serial, "BBHYPER_DISK_IO_READY\n");
    for (;;) {
        char command;
        if (read(serial, &command, 1) != 1) {
            return EXIT_FAILURE;
        }
        if (command == 'r' || command == 'w' || command == 'R' || command == 'W') {
            measure(serial, disk, buffer, command);
        }
    }
}
