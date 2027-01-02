/* SPDX-License-Identifier: Apache-2.0 */
#ifndef UPF_H
#define UPF_H
#include "bench.h"
#include <arpa/inet.h>
#include <netinet/in.h>
#include <sys/socket.h>

#define SESSIONS 4096
/* Mandatory GTP-U header (3GPP TS 29.281): flags, type 0xff = G-PDU, length, TEID. */
struct __attribute__((packed)) gtpu { uint8_t flags, type; uint16_t len; uint32_t teid; };
/* Inner packet of this benchmark. */
struct __attribute__((packed)) inner { uint64_t seq, tx_ns; uint8_t measured, pad[183]; };

static inline int udp_bind(int port)
{
	struct sockaddr_in a = { .sin_family = AF_INET, .sin_port = htons(port),
				 .sin_addr.s_addr = htonl(INADDR_LOOPBACK) };
	int fd = socket(AF_INET, SOCK_DGRAM, 0), buf = 8 << 20;

	if (fd < 0 || bind(fd, (void *)&a, sizeof(a)))
		die("bind");
	if (setsockopt(fd, SOL_SOCKET, SO_RCVBUFFORCE, &buf, sizeof(buf)))
		setsockopt(fd, SOL_SOCKET, SO_RCVBUF, &buf, sizeof(buf));
	return fd;
}
static inline int udp_connect(int port)
{
	struct sockaddr_in a = { .sin_family = AF_INET, .sin_port = htons(port),
				 .sin_addr.s_addr = htonl(INADDR_LOOPBACK) };
	int fd = socket(AF_INET, SOCK_DGRAM, 0);

	if (fd < 0 || connect(fd, (void *)&a, sizeof(a)))
		die("connect");
	return fd;
}
#endif
