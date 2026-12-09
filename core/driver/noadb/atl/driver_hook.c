/* driver_hook.c — the no-adb driver hook relay (see noadb/atl/README.md).
 *
 * The agentdroid CLI launches this launcher with
 * --agentdroid-driver=<address> and expects a JSON hook endpoint on that
 * address (core/driver/noadb/hook.go defines the contract). The Java side
 * of the hook (android.atl.AgentDroidDriver) serves the contract on a
 * loopback TCP socket and publishes its port in a port file; this relay
 * binds the address the driver asked for — typically an abstract Unix
 * socket, which Java cannot bind — and pipes bytes between the two.
 */

#include "driver_hook.h"

#include <arpa/inet.h>
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <sys/un.h>
#include <netinet/in.h>
#include <unistd.h>

#define PORTFILE_TIMEOUT_MS 30000

/* relay one accepted connection to the Java hook endpoint */
static void *conn_relay(void *arg)
{
	int client = (int)(intptr_t)arg;
	char portbuf[32] = {0};
	const char *portfile = getenv("AGENTDROID_HOOK_PORTFILE");

	/* wait for the Java side to publish its port; the driver retries for
	 * a while, but a hook request racing the VM boot gets a clean EOF
	 * instead of a hang */
	for (int waited = 0; waited < PORTFILE_TIMEOUT_MS; waited += 100) {
		int fd = open(portfile, O_RDONLY);
		if (fd >= 0) {
			ssize_t n = read(fd, portbuf, sizeof(portbuf) - 1);
			close(fd);
			if (n > 0)
				break;
		}
		if (waited + 100 >= PORTFILE_TIMEOUT_MS)
			goto out_close;
		usleep(100 * 1000);
	}
	portbuf[strcspn(portbuf, " \t\r\n")] = '\0';
	if (!portbuf[0])
		goto out_close;

	int port = atoi(portbuf);
	if (port <= 0 || port > 65535)
		goto out_close;

	struct sockaddr_in addr = {0};
	addr.sin_family = AF_INET;
	addr.sin_port = htons(port);
	inet_pton(AF_INET, "127.0.0.1", &addr.sin_addr);
	int upstream = socket(AF_INET, SOCK_STREAM, 0);
	if (upstream < 0 || connect(upstream, (struct sockaddr *)&addr, sizeof(addr)) < 0) {
		if (upstream >= 0)
			close(upstream);
		goto out_close;
	}

	/* byte pump: abstract socket <-> loopback TCP, no reinterpretation */
	struct pollfd fds[2];
	char buf[65536];
	for (;;) {
		fds[0].fd = client;
		fds[0].events = POLLIN;
		fds[1].fd = upstream;
		fds[1].events = POLLIN;
		if (poll(fds, 2, -1) < 0) {
			if (errno == EINTR)
				continue;
			break;
		}
		ssize_t n;
		if (fds[0].revents & (POLLIN | POLLERR | POLLHUP)) {
			n = read(client, buf, sizeof(buf));
			if (n <= 0)
				break;
			for (ssize_t off = 0; off < n; off += write(upstream, buf + off, n - off))
				;
		}
		if (fds[1].revents & (POLLIN | POLLERR | POLLHUP)) {
			n = read(upstream, buf, sizeof(buf));
			if (n <= 0)
				break;
			for (ssize_t off = 0; off < n; off += write(client, buf + off, n - off))
				;
		}
	}
	close(upstream);
out_close:
	close(client);
	return NULL;
}

/* accept loop: one relay thread per driver connection */
static void *accept_loop(void *arg)
{
	int fd = (int)(intptr_t)arg;
	for (;;) {
		int client = accept(fd, NULL, NULL);
		if (client < 0) {
			if (errno == EINTR)
				continue;
			break;
		}
		pthread_t tid;
		pthread_attr_t attr;
		pthread_attr_init(&attr);
		pthread_attr_setdetachstate(&attr, PTHREAD_CREATE_DETACHED);
		if (pthread_create(&tid, &attr, conn_relay, (void *)(intptr_t)client) != 0)
			close(client);
	}
	close(fd);
	return NULL;
}

/* bind the driver address and serve the relay until the process exits.
 * Binds synchronously (so failures surface at launch), accepts in a
 * detached thread so the GTK main loop is never blocked. */
void driver_hook_start(const char *spec)
{
	fprintf(stderr, "driver hook: start called with spec=%s\n", spec ? spec : "(null)");
	if (!spec || !spec[0])
		return;

	int fd = socket(AF_UNIX, SOCK_STREAM, 0);
	if (fd < 0)
		return;

	struct sockaddr_un addr = {0};
	addr.sun_family = AF_UNIX;
	if (spec[0] == '@') {
		/* abstract namespace: leading NUL, no filesystem footprint */
		size_t len = strlen(spec + 1);
		if (len >= sizeof(addr.sun_path)) {
			close(fd);
			return;
		}
		addr.sun_path[0] = '\0';
		memcpy(addr.sun_path + 1, spec + 1, len);
	} else {
		if (strlen(spec) >= sizeof(addr.sun_path)) {
			close(fd);
			return;
		}
		strncpy(addr.sun_path, spec, sizeof(addr.sun_path) - 1);
		unlink(spec); /* stale socket from a previous run */
	}

	if (bind(fd, (struct sockaddr *)&addr, sizeof(addr)) < 0 || listen(fd, 16) < 0) {
		fprintf(stderr, "driver hook: cannot bind %s: %s\n", spec, strerror(errno));
		close(fd);
		return;
	}

	pthread_t tid;
	if (pthread_create(&tid, NULL, accept_loop, (void *)(intptr_t)fd) != 0) {
		fprintf(stderr, "driver hook: cannot start relay thread: %s\n", strerror(errno));
		close(fd);
		return;
	}
	pthread_detach(tid);
}
