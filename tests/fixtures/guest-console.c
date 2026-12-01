#include <errno.h>
#include <fcntl.h>
#include <linux/input.h>
#include <poll.h>
#include <stdbool.h>
#include <stdio.h>
#include <sys/ioctl.h>
#include <sys/reboot.h>
#include <unistd.h>

int main(void)
{
    struct pollfd devices[64];
    bool keyboard = false;
    bool pointer = false;
    size_t count = 0;
    for (int attempt = 0; attempt < 50; attempt++) {
        keyboard = false;
        pointer = false;
        count = 0;
        for (size_t i = 0; i < sizeof(devices) / sizeof(*devices); i++) {
            char path[40];
            unsigned char keys[(KEY_MAX + 8) / 8] = {0};
            snprintf(path, sizeof(path), "/dev/input/event%zu", i);
            int fd = open(path, O_RDONLY | O_NONBLOCK);
            if (fd < 0) {
                continue;
            }
            if (ioctl(fd, EVIOCGBIT(EV_KEY, sizeof(keys)), keys) < 0) {
                close(fd);
                continue;
            }
            bool has_key = (keys[KEY_A / 8] >> (KEY_A % 8)) & 1;
            bool has_button = (keys[BTN_LEFT / 8] >> (BTN_LEFT % 8)) & 1;
            bool has_power = (keys[KEY_POWER / 8] >> (KEY_POWER % 8)) & 1;
            if (has_key || has_button || has_power) {
                keyboard |= has_key;
                pointer |= has_button;
                devices[count++] = (struct pollfd){.fd = fd, .events = POLLIN};
            } else {
                close(fd);
            }
        }
        if (keyboard && pointer) {
            break;
        }
        for (size_t i = 0; i < count; i++) {
            close(devices[i].fd);
        }
        usleep(100000);
    }
    if (!keyboard || !pointer) {
        fputs("Graphical console probe did not find both input devices\n", stderr);
        return 1;
    }

    setvbuf(stdout, NULL, _IOLBF, 0);
    puts("BBHYPER_GRAPHICAL_VM_READY");
    bool received_input = false;
    for (;;) {
        int ready = poll(devices, count, received_input ? -1 : 1000);
        if (ready < 0) {
            if (errno == EINTR) {
                continue;
            }
            return 1;
        }
        if (ready == 0) {
            puts("BBHYPER_GRAPHICAL_VM_READY");
        }
        for (size_t i = 0; i < count; i++) {
            if (devices[i].revents & (POLLERR | POLLHUP | POLLNVAL)) {
                return 1;
            }
            if (!(devices[i].revents & POLLIN)) {
                continue;
            }
            struct input_event event;
            while (read(devices[i].fd, &event, sizeof(event)) == sizeof(event)) {
                if (event.type == EV_KEY && event.value == 1) {
                    if (event.code == KEY_A) {
                        received_input = true;
                        puts("BBHYPER_GRAPHICAL_KEY_OK");
                    } else if (event.code == BTN_LEFT) {
                        received_input = true;
                        puts("BBHYPER_GRAPHICAL_MOUSE_OK");
                    } else if (event.code == KEY_POWER) {
                        if (reboot(RB_POWER_OFF) < 0) {
                            perror("Could not power off the console test guest");
                            return 1;
                        }
                    }
                }
            }
        }
    }
}
