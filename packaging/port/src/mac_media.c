/* Per-flow source-port selection for an authenticated Googlevideo peer.
 * No general-purpose listener. The resolver can propose only a local port.
 * The peer, local interface and application socket come from the original
 * packet and are immutable. Failure before commit uses ordinary forwarding.
 */
#ifdef __APPLE__
#include "checksum.h"
#include "mac_media.h"
#include "macsend.h"

#include <arpa/inet.h>
#include <errno.h>
#include <fcntl.h>
#include <net/if.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <time.h>
#include <unistd.h>

#define MEDIA_FLOWS 32
#define MEDIA_PACKETS 40
#define MEDIA_WAIT_MS 1300
#define MEDIA_RETRY_MS 8000
#define MEDIA_IDLE_MS 60000
#define MEDIA_PACKET_MAX 1500
#define MEDIA_CONTROL_MAX 96

struct queued_packet {
	uint16_t length;
	uint8_t bytes[MEDIA_PACKET_MAX] __attribute__((aligned(8)));
};

struct media_flow {
	uint32_t id;
	struct in_addr client, peer;
	uint16_t client_port; /* network order */
	int fd;
	uint64_t expires;
	size_t queued;
	struct queued_packet *queue;
};

static int control = -1;
static bool armed;
static unsigned int interface_index;
static uint32_t serial;
static struct media_flow flows[MEDIA_FLOWS];

// After returning a first packet to normal forwarding, never move its
// immediate retransmissions to a different source port. Keep only the tuple.
struct recent_fallback {
	struct in_addr client, peer;
	uint16_t client_port;
	uint64_t until;
};
static struct recent_fallback recent[MEDIA_FLOWS];
static size_t recent_index;

static uint64_t media_time(void)
{
	struct timespec ts;
	clock_gettime(CLOCK_MONOTONIC, &ts);
	return (uint64_t)ts.tv_sec * 1000 + (uint64_t)ts.tv_nsec / 1000000;
}

static bool nonblocking(int fd)
{
	int flags = fcntl(fd, F_GETFL);
	return fd < FD_SETSIZE && flags >= 0 &&
		fcntl(fd, F_SETFL, flags | O_NONBLOCK) == 0 &&
		fcntl(fd, F_SETFD, FD_CLOEXEC) == 0;
}

void media_start(const char *device)
{
	const char *v = getenv("VETRA_MEDIA_FD");
	int type;
	socklen_t len = sizeof(type);
	struct sockaddr_storage addr;
	if (!device || !v || strcmp(v, "3") || !geteuid() ||
		!(interface_index = if_nametoindex(device)) ||
		getsockopt(3, SOL_SOCKET, SO_TYPE, &type, &len) || type != SOCK_DGRAM)
		return;
	len = sizeof(addr);
	if (getsockname(3, (struct sockaddr *)&addr, &len) || addr.ss_family != AF_UNIX || !nonblocking(3))
		return;
	control = 3;
}

static void clear_queue(struct media_flow *flow)
{
	if (flow->queue)
	{
		memset(flow->queue, 0, flow->queued * sizeof(*flow->queue));
		free(flow->queue);
		flow->queue = NULL;
	}
	flow->queued = 0;
}

static void release_flow(struct media_flow *flow)
{
	if (flow->id && flow->fd >= 0) close(flow->fd);
	clear_queue(flow);
	memset(flow, 0, sizeof(*flow));
}

void media_stop(void)
{
	for (size_t i = 0; i < MEDIA_FLOWS; ++i) release_flow(&flows[i]);
	if (control >= 0) close(control);
	control = -1;
	armed = false;
	memset(recent, 0, sizeof(recent));
	recent_index = 0;
}

// Only accept ordinary unfragmented IPv4 UDP to the public TLS port.
// The Go side independently checks the public address and full hostname.
static bool public_address(uint32_t address)
{
	uint32_t n = ntohl(address);
	unsigned a = n >> 24, b = (n >> 16) & 255, c = (n >> 8) & 255;
	return a && a < 224 && a != 10 && a != 127 &&
		!(a == 100 && b >= 64 && b < 128) && !(a == 169 && b == 254) &&
		!(a == 172 && b >= 16 && b < 32) &&
		!(a == 192 && (b == 168 || (b == 0 && (c == 0 || c == 2)) || (b == 88 && c == 99))) &&
		!(a == 198 && (b == 18 || b == 19 || (b == 51 && c == 100))) &&
		!(a == 203 && b == 0 && c == 113);
}

static bool regular(const struct ip *ip, const struct udphdr *udp)
{
	return ip && udp && ip->ip_v == 4 && ip->ip_hl == 5 && ip->ip_p == IPPROTO_UDP &&
		!(ntohs(ip->ip_off) & (IP_MF | IP_OFFMASK)) && udp->uh_dport == htons(443) &&
		ntohs(udp->uh_sport) >= 1024 && public_address(ip->ip_dst.s_addr);
}

static bool same_flow(const struct media_flow *f, const struct ip *ip, const struct udphdr *udp)
{
	return f->id && f->peer.s_addr == ip->ip_dst.s_addr &&
		f->client.s_addr == ip->ip_src.s_addr && f->client_port == udp->uh_sport;
}

void media_consider(const struct ip *ip, const struct udphdr *udp, const char *host)
{
	if (!armed || !host || !regular(ip, udp)) return;
	static const char suffix[] = ".googlevideo.com";
	size_t n = strnlen(host, MEDIA_CONTROL_MAX);
	if (n > MEDIA_CONTROL_MAX - 9 || n <= sizeof(suffix) || host[0] != 'r' ||
		strcmp(host + n - (sizeof(suffix)-1), suffix)) return;
	uint64_t now = media_time();
	struct media_flow *slot = NULL;
	for (size_t i = 0; i < MEDIA_FLOWS; ++i)
	{
		struct media_flow *f = &flows[i];
		const struct recent_fallback *r = &recent[i];
		if (r->until > now && r->peer.s_addr == ip->ip_dst.s_addr &&
			r->client.s_addr == ip->ip_src.s_addr && r->client_port == udp->uh_sport) return;
		// While the resolver checks this endpoint its own handshakes
		// must take the ordinary path. Never recursively select a port.
		if (same_flow(f, ip, udp) || (f->id && f->fd < 0 && f->peer.s_addr == ip->ip_dst.s_addr)) return;
		if (!f->id && !slot) slot = f;
	}
	if (!slot || !(slot->queue = calloc(MEDIA_PACKETS, sizeof(*slot->queue)))) return;
	if (++serial == 0) ++serial;
	slot->id = serial;
	slot->fd = -1;
	slot->client = ip->ip_src;
	slot->peer = ip->ip_dst;
	slot->client_port = udp->uh_sport;
	slot->expires = now + MEDIA_WAIT_MS;
	uint8_t msg[MEDIA_CONTROL_MAX] = {'Q'};
	uint32_t id = htonl(serial);
	memcpy(msg+1, &id, 4);
	memcpy(msg+5, &slot->peer.s_addr, 4);
	memcpy(msg+9, host, n);
	if (send(control, msg, n+9, 0) != (ssize_t)(n+9)) release_flow(slot);
}

static void fallback(struct media_flow *f)
{
	recent[recent_index] = (struct recent_fallback){
		f->client, f->peer, f->client_port, media_time() + MEDIA_RETRY_MS
	};
	recent_index = (recent_index + 1) % MEDIA_FLOWS;
	// Disarm first so that the normal BPF sender cannot recurse.
	f->id = 0;
	for (size_t j = 0; j < f->queued; ++j)
		macsend_packet(AF_INET, f->queue[j].bytes, f->queue[j].length);
	release_flow(f);
}

static bool forward(int fd, const uint8_t *packet, size_t length)
{
	const size_t header = sizeof(struct ip) + sizeof(struct udphdr);
	return length >= header && send(fd, packet+header, length-header, 0) == (ssize_t)(length-header);
}

bool media_send(const void *packet, size_t length)
{
	if (!armed || !packet || length < 28) return false;
	// Raw send buffers need not have native alignment.
	struct ip ip;
	struct udphdr udp;
	memcpy(&ip, packet, sizeof(ip));
	memcpy(&udp, (const uint8_t *)packet + sizeof(ip), sizeof(udp));
	if (!regular(&ip, &udp) || ntohs(udp.uh_ulen) != length-20 || ntohs(ip.ip_len) != length) return false;
	for (size_t i = 0; i < MEDIA_FLOWS; ++i)
	{
		struct media_flow *f = &flows[i];
		if (!same_flow(f, &ip, &udp)) continue;
		if (f->fd >= 0)
		{
			f->expires = media_time() + MEDIA_IDLE_MS;
			// The connection has already started. Do not send a duplicate
			// through a different port on a transient backpressure error.
			(void)forward(f->fd, packet, length);
			return true;
		}
		if (f->queued >= MEDIA_PACKETS || length > MEDIA_PACKET_MAX)
		{
			fallback(f);
			return false;
		}
		struct queued_packet *q = &f->queue[f->queued++];
		q->length = (uint16_t)length;
		memcpy(q->bytes, packet, length);
		return true;
	}
	return false;
}

static int open_peer(const struct media_flow *f, uint16_t port)
{
	if (ntohs(port) < 49152 || port == f->client_port) return -1;
	int fd = socket(AF_INET, SOCK_DGRAM, IPPROTO_UDP);
	if (fd < 0) return -1;
	struct sockaddr_in local = {.sin_len=sizeof(local), .sin_family=AF_INET,
		.sin_port=port, .sin_addr=f->client};
	struct sockaddr_in peer = {.sin_len=sizeof(peer), .sin_family=AF_INET,
		.sin_port=htons(443), .sin_addr=f->peer};
	// Never share or steal a socket. The source must still be a local
	// address on the original interface. connect confines received replies.
	if (!nonblocking(fd) ||
		setsockopt(fd, IPPROTO_IP, IP_BOUND_IF, &interface_index, sizeof(interface_index)) ||
		bind(fd, (const struct sockaddr *)&local, sizeof(local)) ||
		connect(fd, (const struct sockaddr *)&peer, sizeof(peer)))
	{
		close(fd);
		return -1;
	}
	int size = 256 * 1024;
	(void)setsockopt(fd, SOL_SOCKET, SO_RCVBUF, &size, sizeof(size));
	return fd;
}

static void accept_control(const uint8_t *msg, size_t size)
{
	if (size == 3 && !memcmp(msg, "VM\1", 3)) { armed = true; return; }
	if (!armed || size != 7 || msg[0] != 'R') return;
	uint32_t id;
	uint16_t port;
	memcpy(&id, msg+1, 4);
	memcpy(&port, msg+5, 2);
	id = ntohl(id);
	if (!id) return;
	for (size_t i = 0; i < MEDIA_FLOWS; ++i)
	{
		struct media_flow *f = &flows[i];
		if (f->id != id || f->fd >= 0) continue;
		uint64_t now = media_time();
		if (now >= f->expires || (f->fd = open_peer(f, port)) < 0)
		{
			fallback(f);
			return;
		}
		f->expires = now + MEDIA_IDLE_MS;
		for (size_t j = 0; j < f->queued; ++j)
			(void)forward(f->fd, f->queue[j].bytes, f->queue[j].length);
		clear_queue(f);
		return;
	}
}

// Return only datagrams read from this flow's connected socket. Both
// addresses and ports are reconstructed from that flow, never from IPC.
static size_t return_header(uint8_t *buffer, size_t payload, const struct media_flow *f)
{
	uint32_t family = htonl(AF_INET);
	memcpy(buffer, &family, sizeof(family));
	struct ip *ip = (struct ip *)(buffer+4);
	struct udphdr *udp = (struct udphdr *)(buffer+24);
	memset(ip, 0, 28);
	ip->ip_v = 4;
	ip->ip_hl = 5;
	ip->ip_len = htons((uint16_t)(28 + payload));
	ip->ip_ttl = 64;
	ip->ip_p = IPPROTO_UDP;
	ip->ip_src = f->peer;
	ip->ip_dst = f->client;
	udp->uh_sport = htons(443);
	udp->uh_dport = f->client_port;
	udp->uh_ulen = htons((uint16_t)(8 + payload));
	udp4_fix_checksum(udp, 8 + payload, &ip->ip_src, &ip->ip_dst);
	ip4_fix_checksum(ip);
	return 32 + payload;
}

void media_watch(fd_set *readable, int *high, struct timeval *timeout, bool *timed)
{
	if (control < 0) return;
	FD_SET(control, readable);
	if (control > *high) *high = control;
	uint64_t now = media_time();
	for (size_t i = 0; i < MEDIA_FLOWS; ++i)
	{
		struct media_flow *f = &flows[i];
		if (recent[i].until && recent[i].until <= now) memset(&recent[i], 0, sizeof(recent[i]));
		if (!f->id) continue;
		if (now >= f->expires)
		{
			if (f->fd < 0) fallback(f);
			else release_flow(f);
			continue;
		}
		if (f->fd >= 0)
		{
			FD_SET(f->fd, readable);
			if (f->fd > *high) *high = f->fd;
		}
		uint64_t ms = f->expires - now;
		if (!*timed || ms * 1000 < (uint64_t)timeout->tv_sec * 1000000 + timeout->tv_usec)
		{
			timeout->tv_sec = ms/1000;
			timeout->tv_usec = ms%1000 * 1000;
			*timed = true;
		}
	}
}

void media_drain(fd_set *readable, int tun)
{
	if (control < 0) return;
	if (FD_ISSET(control, readable))
	{
		for (size_t j = 0; j < 8; ++j)
		{
			uint8_t msg[8];
			ssize_t n = recv(control, msg, sizeof(msg), 0);
			if (n <= 0) break;
			accept_control(msg, (size_t)n);
		}
	}
	for (size_t i = 0; i < MEDIA_FLOWS; ++i)
	{
		struct media_flow *f = &flows[i];
		if (!f->id || f->fd < 0 || !FD_ISSET(f->fd, readable)) continue;
		// Cap each batch so a single active stream cannot starve the
		// control socket, the utun reader or the engine's existing timers.
		for (size_t j = 0; j < 16; ++j)
		{
			uint8_t packet[32 + 2049] __attribute__((aligned(8)));
			ssize_t n = recv(f->fd, packet+32, sizeof(packet)-32, 0);
			if (n < 0) break;
			if (n == 0 || n > 2048) continue;
			size_t bytes = return_header(packet, (size_t)n, f);
			(void)write(tun, packet, bytes);
		}
	}
}
#endif
