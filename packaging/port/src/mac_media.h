#pragma once
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>
#include <netinet/in.h>
#include <netinet/ip.h>
#include <netinet/udp.h>
#include <sys/select.h>
#include <sys/time.h>

// Only called on the single-threaded macOS utun packet loop.
void media_start(const char *device);
void media_stop(void);
void media_consider(const struct ip *, const struct udphdr *, const char *name);
bool media_send(const void *packet, size_t length);
void media_watch(fd_set *readable, int *high, struct timeval *timeout, bool *timed);
void media_drain(fd_set *readable, int tun);
