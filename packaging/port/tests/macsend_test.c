/* Synthetic macOS sender tests. No real devices or user traffic. */
#include <assert.h>
#include <errno.h>
#include <fcntl.h>
#include <ifaddrs.h>
#include <net/bpf.h>
#include <net/ethernet.h>
#include <net/if.h>
#include <net/if_dl.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <sys/ioctl.h>
#include <unistd.h>

static int step, writes, closed, fail_filter;
static uint8_t sent[14 + 65535] __attribute__((aligned(8)));
static const uint8_t sender[6] = {2, 0, 0, 0, 0, 1};
static const uint8_t gateway[6] = {2, 0, 0, 0, 0, 2};
static struct ifaddrs iface;
static struct sockaddr_dl link_address;

static int addresses(struct ifaddrs **list)
{
    link_address.sdl_family = AF_LINK;
    link_address.sdl_alen = 6;
    memcpy(LLADDR(&link_address), sender, 6);
    iface.ifa_name = "en42";
    iface.ifa_addr = (struct sockaddr *)&link_address;
    *list = &iface;
    return 0;
}
static int open_device(const char *path, int flags)
{
    assert(!strcmp(path, "/dev/bpf0"));
    assert((flags & O_ACCMODE) == O_WRONLY && (flags & O_CLOEXEC));
    return 42;
}
static int control_device(int fd, unsigned long op, void *arg)
{
    assert(fd == 42);
    static const unsigned long order[] = {BIOCSETF, BIOCSETIF, BIOCGDLT, BIOCSHDRCMPLT};
    assert(step < 4 && op == order[step]);
    step++;
    if (op == BIOCSETF) {
        struct bpf_program *filter = arg;
        assert(filter->bf_len == 1 && filter->bf_insns[0].code == (BPF_RET | BPF_K));
        assert(filter->bf_insns[0].k == 0);
        if (fail_filter) return -1;
    } else if (op == BIOCSETIF) {
        assert(!strcmp(((struct ifreq *)arg)->ifr_name, "en42"));
    } else if (op == BIOCGDLT) {
        *(int *)arg = DLT_EN10MB;
    }
    return 0;
}
static int close_device(int fd)
{
    assert(fd == 42);
    closed++;
    return 0;
}
static ssize_t capture(int fd, const void *buf, size_t n)
{
    assert(fd == 42 && n <= sizeof(sent) && n >= 14);
    memcpy(sent, buf, n);
    writes++;
    return (ssize_t)n;
}

#define getifaddrs addresses
#define freeifaddrs(x) ((void)(x))
#define open open_device
#define close close_device
#define ioctl control_device
#define write capture
#include "../src/macsend.c"

int main(void)
{
    setenv("ZAPRET_IFACE", "en42", 1);
    setenv("ZAPRET_GATEWAY_MAC", "02:00:00:00:00:02", 1);
    unsetenv("ZAPRET_GATEWAY6_MAC");
    fail_filter = 1;
    assert(!macsend_preinit() && closed == 1 && step == 1 && bpf_fd == -1);
    step = fail_filter = 0;
    assert(macsend_preinit() && step == 4);

    static uint8_t raw[65535];
    raw[0] = 0x45;
    assert(!macsend_packet(AF_INET, NULL, 20));
    assert(!macsend_packet(AF_INET, raw, 65536));
    assert(!macsend_packet(AF_INET6, raw, 40));
    assert(!macsend_packet(AF_UNSPEC, raw, 20));
    for (int header = 0; header <= 15; header++) {
        raw[0] = (uint8_t)(0x40 | header);
        for (size_t size = 0; size < 64; size++) {
            int before = writes;
            int valid = header >= 5 && (size_t)header * 4 <= size;
            assert(macsend_packet(AF_INET, raw, size) == valid);
            assert(writes == before + valid);
            if (valid) assert(ip4_compute_csum(sent + 14, header * 4) == 0);
        }
    }
    raw[0] = 0x45;
    assert(macsend_packet(AF_INET, raw, sizeof(raw)));
    assert(!memcmp(sent, gateway, 6) && !memcmp(sent + 6, sender, 6));
    assert(sent[12] == 8 && sent[13] == 0 && sent[14] == 0x45);
    raw[0] = 0x60;
    assert(!macsend_packet(AF_INET6, raw, 39));
    assert(macsend_packet(AF_INET6, raw, 40));
    assert(sent[12] == 0x86 && sent[13] == 0xdd && sent[14] == 0x60);
    macsend_cleanup();
    assert(closed == 2 && !macsend_packet(AF_INET6, raw, 40));
    puts("OK transmit-only BPF fixture, 1024 IPv4 header/length combinations, IPv6 boundaries and cleanup");
    return 0;
}
