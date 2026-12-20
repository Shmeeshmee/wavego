# Using the page from a phone

By default the page answers only on the computer (`127.0.0.1:7878`, no sign-in). `wavego serve --remote` adds a
second listener with TLS that a phone can reach from anywhere. There is no server of wavego's own in between: the
phone talks straight to your computer, and only a phone you paired with a QR code is let in. Without `--remote`
nothing changes.

Read [What it exposes](#what-it-exposes) before you open a port.

## P1 Start the remote listener

    wavego serve --remote 0.0.0.0:7443 [--public <host[:port]>]

- The loopback listener stays as it is. The remote one is a second listener on the address you give.
- It always speaks TLS. On first use wavego makes a self-signed certificate (ECDSA P-256, valid 2 years, for the
  host names and addresses of the machine and the `--public` name) and keeps it in `<config folder>/wavego/remote/`
  (`cert.pem`, and `key.pem` with mode 0600). `serve` prints its SHA-256 fingerprint at start, and the Settings page
  shows it.
- `--public` is the address a phone uses: a router's forwarded port or a dynamic DNS name. It goes into the QR code
  and into the certificate's names. Without it, wavego uses the first non-loopback address of the machine and the
  listener's port, which works for a phone on the same Wi-Fi.
- Every request on the remote listener needs a paired device's cookie, except `GET /pair` and `POST /pair`. Without
  one the answer is status 401 and a short page: "This page is paired by QR code from the wavego settings on the
  computer."
- While the listener is on, the header shows "remote on" on both listeners. `wavego doctor` has a `remote` line:
  on or off, the address, the certificate's fingerprint and expiry, and the paired devices.

## P2 Pair a phone

1. Keep `wavego serve --remote …` running.
2. On the computer run `wavego pair`, or open Settings on the loopback page (`http://127.0.0.1:7878/settings`) and
   use "Pair a phone" (that box exists on the loopback listener only). Both make a pairing code and show a QR code
   of `https://<public>/pair#<code>`, the same address as text, and the certificate's fingerprint.
3. Scan the QR code with the phone. The browser warns once about the certificate (it is self-signed); compare the
   fingerprint the browser shows with the one on the computer, then accept.
4. The page asks for a device name (default: the browser's platform) and posts the code to `POST /pair`. A valid
   code gives the phone a cookie (`Secure`, `HttpOnly`, `SameSite=Strict`, path `/`, 1 year). wavego keeps only the
   SHA-256 of the token, in `<WAVEGO_HOME>/devices.json` (mode 0600).

A code is 32 random bytes, works once and expires after 10 minutes. The part after `#` is never sent in a request
line, so it is not logged. Ten failed pairing or cookie checks from one address within a minute give status 429 for
the next ten minutes.

Paired devices are listed on the Settings page (loopback only) with name, paired, last seen and **Remove**, which ends
that device at once. `wavego pair --list` and `wavego pair --remove <name>` do the same from a terminal. **Remove a
lost phone at once.**

## Reaching the computer from outside

### Same network

Nothing to set up: use the default `--public` and keep the phone on the same Wi-Fi.

### Port forward and a dynamic DNS name

This opens a port on your router to the internet. Do it only if you accept that (see below).

1. Give the computer a fixed address on your network: in the router, reserve the computer's current address for its
   hardware address (often "DHCP reservation").
2. In the router's admin page find "Port forwarding" (sometimes "Virtual server"). Add a rule: external port 7443,
   TCP, to the computer's reserved address, port 7443.
3. Your provider changes your public address from time to time. Get a free name from a dynamic DNS service
   and enter it in the router's "Dynamic DNS" box (or run the service's updater on the computer), so the name always
   points at your router.
4. Start `wavego serve --remote 0.0.0.0:7443 --public your-name.example.org:7443`, then pair as above. The name is
   in the certificate, and the QR code carries it.
5. If the phone cannot connect, check the computer's firewall allows port 7443 and that your provider does not put
   the router behind a shared address.

### Tailscale, the private alternative

Tailscale gives the computer and the phone a private network, so no port is opened to the internet.

1. Install Tailscale on the computer and the phone, and sign in to the same account.
2. Note the computer's Tailscale name or address.
3. Start `wavego serve --remote 0.0.0.0:7443 --public <that name>:7443` and pair as above.

Only your own devices on that network can even reach the port; the pairing cookie still applies.

## What it exposes

- The remote listener shows the page to whoever has a paired phone: runs, reports and transcripts included.
- Port forwarding opens a port on the router to the internet. Anyone can reach it and try; only the pairing code and
  the cookie keep them out. Prefer Tailscale if you can.
- The self-signed certificate makes the phone warn once. That is expected; compare the fingerprint.
- Remove a lost phone at once.
- From the page, on either listener, a run can be stopped and resumed and a question answered, but a plan is never
  started, a pull request never landed, a run never rolled back and the allow list never changed.

See also [PAGE](PAGE.md), [COMMANDS](COMMANDS.md) and [SECURITY](../SECURITY.md).
