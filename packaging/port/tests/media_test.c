/* Synthetic traffic on anonymous socket pairs. No network or packet access. */
#include <assert.h>
#include <stdio.h>
#include "../src/mac_media.c"

static size_t passed;
static uint8_t original[1228] __attribute__((aligned(8)));

bool macsend_packet(sa_family_t family, const void *packet, size_t length)
{
	assert(family == AF_INET && length == sizeof(original));
	assert(!memcmp(original, packet, length));
	assert(!media_send(packet, length)); /* no recursive fallback */
	++passed;
	return true;
}

static void pair(int p[2])
{
	assert(!socketpair(AF_UNIX, SOCK_DGRAM, 0, p));
	assert(nonblocking(p[0]) && nonblocking(p[1]));
}

int main(void)
{
	int ctrl[2], peer[2], tunnel[2];
	pair(ctrl);
	pair(peer);
	pair(tunnel);
	control = ctrl[0];
	struct ip *ip = (struct ip *)original;
	struct udphdr *udp = (struct udphdr *)(original+20);
	ip->ip_v = 4;
	ip->ip_hl = 5;
	ip->ip_p = IPPROTO_UDP;
	ip->ip_len = htons(sizeof(original));
	inet_pton(AF_INET, "192.0.2.3", &ip->ip_src);
	inet_pton(AF_INET, "142.251.110.11", &ip->ip_dst);
	udp->uh_sport = htons(53134);
	udp->uh_dport = htons(443);
	udp->uh_ulen = htons(sizeof(original)-20);
	original[28] = 192;
	const char *host = "rr1---sn-example01-abcd.googlevideo.com";
	struct media_flow *f = &flows[0];
	media_consider(ip, udp, host);
	assert(!f->id);
	accept_control((const uint8_t *)"VM\1", 3);
	assert(armed);
	media_consider(ip, udp, "notgooglevideo.com");
	media_consider(ip, udp, "rr1---sn-test.googlevideo.com.example");
	media_consider(ip, udp, NULL);
	assert(!f->id && !media_send(NULL, 0));
	uint32_t pub = ip->ip_dst.s_addr;
	const char *deny[] = {"0.0.0.0","10.1.1.2","100.64.1.1","127.0.0.1","169.254.1.2","172.16.0.1","192.0.2.1","192.168.1.1","198.18.0.1","203.0.113.1","224.0.0.1","255.255.255.255"};
	for (size_t i = 0; i < sizeof(deny)/sizeof(*deny); ++i) {
		assert(inet_pton(AF_INET, deny[i], &ip->ip_dst));
		media_consider(ip, udp, host);
		assert(!f->id);
	}
	ip->ip_dst.s_addr = pub;
	udp->uh_dport = htons(444);
	media_consider(ip, udp, host);
	assert(!f->id);
	udp->uh_dport = htons(443);
	media_consider(ip, udp, host);
	assert(f->id && f->fd < 0);
	uint8_t buf[4096] __attribute__((aligned(8)));
	ssize_t n = recv(ctrl[1], buf, sizeof(buf), 0);
	assert(n == (ssize_t)(9+strlen(host)) && buf[0] == 'Q');
	assert(!memcmp(buf+5, &pub, 4) && !memcmp(buf+9, host, strlen(host)));
	uint8_t reply[8] = {'R'};
	memcpy(reply+1, buf+1, 4);
	udp->uh_sport = htons(53135);
	media_consider(ip, udp, host);
	assert(!flows[1].id && !media_send(original,sizeof(original)));
	udp->uh_sport = htons(53134);
	for (size_t i=0; i<28; ++i) assert(!media_send(original,i));
	uint8_t raw[sizeof(original)+1] __attribute__((aligned(8)));
	memcpy(raw+1, original, sizeof(original));
	assert(media_send(raw+1,sizeof(original)));
	assert(f->queued == 1);
	for (size_t i=0; i<7; ++i) accept_control(reply,i);
	accept_control(reply,8);
	assert(f->queued == 1 && !passed);
	accept_control(reply,7);
	assert(!f->id && !f->queue && passed == 1);
	media_consider(ip,udp,host);
	assert(!f->id && !media_send(original,sizeof(original)));
	recent[0].until = media_time();
	media_consider(ip,udp,host);
	assert(media_send(original,sizeof(original)));
	accept_control(reply,7); /* stale request */
	assert(f->queued == 1);
	fd_set set;
	int high=0;
	struct timeval tv={2,0};
	bool timed=true;
	FD_ZERO(&set);
	media_watch(&set,&high,&tv,&timed);
	assert(timed && high >= control && tv.tv_sec < 2);
	f->expires = 0;
	media_watch(&set,&high,&tv,&timed);
	assert(!f->id && passed == 2);
	media_consider(ip,udp,host);
	assert(!f->id);
	udp->uh_sport = htons(53136);
	media_consider(ip,udp,host);
	for (unsigned i=0; i<MEDIA_PACKETS; ++i) assert(media_send(original,sizeof(original)));
	assert(!media_send(original,sizeof(original)));
	assert(!f->id && passed == 2+MEDIA_PACKETS);
	udp->uh_sport = htons(53137);
	media_consider(ip,udp,host);
	clear_queue(f);
	f->fd=peer[0];
	assert(media_send(original,sizeof(original)));
	assert(recv(peer[1],buf,sizeof(buf),0)==1200 && !memcmp(buf,original+28,1200));
	assert(send(peer[1],original+28,1200,0)==1200);
	FD_ZERO(&set);FD_SET(peer[0],&set);
	media_drain(&set,tunnel[0]);
	assert(recv(tunnel[1],buf,sizeof(buf),0)==1232);
	struct ip *back=(struct ip *)(buf+4);
	struct udphdr *answer=(struct udphdr *)(buf+24);
	assert(buf[3]==AF_INET && !ip4_compute_csum(back,20));
	assert(back->ip_src.s_addr==pub && back->ip_dst.s_addr==ip->ip_src.s_addr);
	assert(answer->uh_sport==htons(443)&&answer->uh_dport==udp->uh_sport);
	assert(ntohs(answer->uh_ulen)==1208 && ntohs(back->ip_len)==1228);
	assert(!memcmp(buf+32,original+28,1200));
	uint16_t sum=answer->uh_sum;
	udp4_fix_checksum(answer,1208,&back->ip_src,&back->ip_dst);
	assert(sum && sum==answer->uh_sum);
	/* Darwin's default local datagram limit can be exactly 2048. */
	int cap=16384;
	assert(!setsockopt(peer[1],SOL_SOCKET,SO_SNDBUF,&cap,sizeof(cap)));
	assert(send(peer[1],buf,2049,0)==2049);
	media_drain(&set,tunnel[0]);
	assert(recv(tunnel[1],buf,sizeof(buf),0)<0);
	media_stop();
	assert(!armed && control<0 && !f->id && !recent_index && !recent[1].until);
	assert(fcntl(peer[0],F_GETFD)<0 && errno==EBADF);
	close(peer[1]); close(ctrl[1]); close(tunnel[0]); close(tunnel[1]);
	puts("OK media scope, timeout, saturation, private control, datagrams, return headers and cleanup");
	return 0;
}
