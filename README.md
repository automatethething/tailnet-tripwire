# Tailnet Tripwire

**Get alerted when something connects to a port nobody should be using.**

> **Example phone alert:** Honeypot alert — `decoy.example` recorded a new connection on TCP 443.
>
> A private forwarder turns a local hit into a notification. Push delivery is optional and configured separately; the tripwire itself needs no notification credentials.

Tailnet Tripwire is a small TCP canary for private Tailscale and Headscale networks. Put it on a dedicated node and pick an unused port. When a peer completes a TCP handshake, the canary closes the socket without reading application data and records the hit. It doesn't run an SSH server, serve a web page, or proxy traffic.

Use it when you want an early warning for unexpected access to a decoy, not a realistic fake service. For protocol emulation, use a honeypot such as [OpenCanary](https://github.com/thinkst/opencanary).

**Independent project.** Tailnet Tripwire is not affiliated with, sponsored by, or endorsed by Tailscale Inc. or Tripwire (Fortra). “Tripwire” describes the detection technique; this project is not the Tripwire product.

## See your first hit in about a minute

You'll need Go and `nc`. From the source directory, start the loopback listener:

```sh
go run . -journal
```

In a second terminal, connect without sending data:

```sh
nc -z -4 localhost 22222
```

In the first terminal, look for `tripwire hit:` followed by a UTC timestamp, source address, and destination port. That is the event a collector can turn into the phone alert above. Repeat connections from the same source are grouped within a one-minute window.

```sh
go test -race ./...
```

## Run it on a tailnet

Use a dedicated Linux guest with a Tailscale client connected to your tailnet. The binary uses only the Go standard library. For a private deployment, use systemd socket activation: it binds the decoy port while the tripwire process runs unprivileged. The current activation mode supports TCP **22 or 443**. Choose a port that isn't already used by a real service on the guest.

```sh
go build -o tailnet-tripwire .
sudo install -m 0755 tailnet-tripwire /usr/local/bin/tailnet-tripwire
```

Save this as `/etc/systemd/system/tailnet-tripwire.socket`. Replace `TAILNET_IPV4` with the guest's address from `tailscale ip -4`. Do not use a wildcard address. If your mesh interface has a different name, update `BindToDevice` to match it.

```ini
[Unit]
After=tailscaled.service

[Socket]
ListenStream=TAILNET_IPV4:443
BindToDevice=tailscale0

[Install]
WantedBy=sockets.target
```

Save this as `/etc/systemd/system/tailnet-tripwire.service`:

```ini
[Service]
ExecStart=/usr/local/bin/tailnet-tripwire -systemd -journal
DynamicUser=yes
NoNewPrivileges=yes
CapabilityBoundingSet=
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
IPAddressDeny=any
```

**Before enabling it**, restrict inbound traffic to the intended mesh interface and port, and block the guest from initiating connections to other peers or production networks. Keep the underlay access your mesh client needs. A tag or node name by itself does not restrict access. Do not expose the socket through public port forwarding or Tailscale Funnel.

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now tailnet-tripwire.socket
sudo journalctl -fu tailnet-tripwire.service
```

From a permitted peer, run `nc -z TAILNET_IPV4 443` and check for a fresh hit. Confirm that off-mesh connections fail and that the guest cannot initiate connections to protected peers. Test those properties again after a guest restart.

## Get notified

- **Logs:** `-journal` writes hit events to stderr (the systemd journal when run as a service). Forward them from a trusted collector to your private alert channel. Keep source addresses local unless you need them in notifications.
- **Local webhook:** Use `-relay` instead of `-journal` to POST hit metadata to an HTTP receiver on IPv4 loopback. The listener does not follow redirects or retry failed deliveries. If you use this mode under systemd, adjust the service’s IP restrictions to permit loopback while leaving other destinations denied.

SimpleX and other push channels are integrations you can run outside the decoy; none is needed for the listener to work. Keep notification credentials off the guest when possible.

## What it misses

A hit means someone connected to the decoy. It does **not** prove compromise, and ordinary scanners or monitoring can trigger it. It cannot see half-open TCP probes, denied traffic, or activity against other hosts or ports. The alert queue is bounded; floods and relay outages can cause events to be dropped. Treat it as a tripwire, not an audit trail or a substitute for network access controls.
