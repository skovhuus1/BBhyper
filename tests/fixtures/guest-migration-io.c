#define _FILE_OFFSET_BITS 64
#define _POSIX_C_SOURCE 200809L
#include <errno.h>
#include <fcntl.h>
#include <inttypes.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <unistd.h>

static void check(int success, const char *description)
{
    if (!success) {
        perror(description);
        exit(EXIT_FAILURE);
    }
}

int main(void)
{
    const int fd = open("/dev/vda", O_RDWR | O_SYNC);
    check(fd >= 0, "open destination disk");
    char page[4096];
    char readback[sizeof page];
    const struct timespec delay = { .tv_nsec = 50000000 };

    for (uint64_t sequence = 1; ; sequence++) {
        memset(page, (int) (sequence & 0xff), sizeof page);
        snprintf(page, 32, "%020" PRIu64, sequence);
        const off_t offset = (sequence % 64) * sizeof page;
        check(pwrite(fd, page, sizeof page, offset) == sizeof page, "synchronous guest write");
        check(fdatasync(fd) == 0, "guest flush");
        check(pread(fd, readback, sizeof readback, offset) == sizeof readback, "guest readback");
        if (memcmp(page, readback, sizeof page) != 0) {
            errno = EIO;
            check(0, "guest data integrity");
        }
        printf("BBH_WRITE %" PRIu64 "\n", sequence);
        fflush(stdout);
        nanosleep(&delay, NULL);
    }
}
