# pki — station certificate authority

The station has a private root CA, "kgbvax Internal CA". It issues the TLS
certificates for internal servers such as scmino. It is infrastructure, not a
slot. The CA is step-ca on the host bunt. The servers get their certificates
through ACME (the protocol that Let's Encrypt uses) and renew them automatically.

| Item | Value |
|------|-------|
| CA host | bunt (`bunt.kgbvax.net`, 192.168.1.156), Ubuntu 22.04, KVM VM |
| Service | `step-ca` (unit in `step-ca/step-ca.service`), user `step`, `STEPPATH=/etc/step-ca`, port 443 |
| ACME directory | `https://bunt.kgbvax.net/acme/acme/directory` |
| Root certificate | `https://bunt.kgbvax.net/roots.pem` |
| Root fingerprint (SHA-256) | `f6639a78bbbcbf9788aa4ca17a68d8b882ce048d92fbf4ae9711494befb4c5e2` |
| Root validity | 2026-12-04 to 2036-12-01 |
| Provisioners | `acme` (ACME, all challenges), `admin` (JWK, manual issue) |
| Leaf lifetime | 30 days default, 90 days maximum |

## Trust the root

A client trusts station certificates only when it has the root certificate.
Download it and make sure that its fingerprint is the one in the table before
you install it.

```bash
curl -fsk https://bunt.kgbvax.net/roots.pem -o kgbvax-root-ca.crt
openssl x509 -in kgbvax-root-ca.crt -noout -fingerprint -sha256
```

- macOS: open the file in Keychain Access, add it to System, set "Always Trust".
- iOS: install the profile, then enable it in Settings > General > About > Certificate Trust Settings.
- Android: Settings > Security > Encryption & credentials > Install a certificate > CA certificate.
- Debian/Ubuntu: copy it to `/usr/local/share/ca-certificates/` and run `sudo update-ca-certificates`.
  `acme-client/deploy.sh` does this on each host that it sets up.

## Keys and passwords

- The intermediate key signs the leaf certificates. It is in
  `/etc/step-ca/secrets/intermediate_ca_key` and is encrypted. step-ca reads the
  password from `/etc/step-ca/password.txt` (0400, user `step`) at start.
- The root key is encrypted with a different password. It is not in the service
  tree: it is in `/root/step-ca-secrets/root_ca_key` on bunt. You need it only
  to make a new intermediate. Keep a copy offline.
- The root key password and the `admin` provisioner password go in the password
  manager, not on bunt.

## Server certificates (ACME client)

`acme-client/deploy.sh` sets up lego on a host:

```bash
cd pki/acme-client
./deploy.sh                                              # scmino
SSH_HOST=io@otherhost DOMAINS="otherhost.kgbvax.net otherhost" ./deploy.sh
```

It installs the root into the system trust store, gets the first certificate
and enables `stationa-lego-renew.timer`. The timer runs daily and renews when
fewer than 10 days are left. lego waits a random time of up to 8 minutes before
a renewal. The certificate goes to `/etc/ssl/stationa/fullchain.pem` and
`key.pem` (group `stationa-tls`, key mode 0640). A service reads it with
`SupplementaryGroups=stationa-tls`.

The challenge is TLS-ALPN-01: step-ca connects to port 443 of the host. lego
listens on port 443 only during a challenge, so port 443 must stay free on the
host. HTTP-01 is not possible on scmino because stationportal holds port 80.

Users of the scmino certificate:

| Service | How it uses the certificate |
|---------|-----------------------------|
| hf-console-web (:8091) | `-tls-cert`/`-tls-key`; reloads the files after a renewal, no restart. Plain http on :8091 redirects to https |

A service that cannot reload its certificate goes in `RELOAD_UNITS` of
`acme-client/deploy.sh`. The install hook restarts those units after each
renewal.

## Rebuild the CA

Do this only after a loss of bunt. A new CA has a new root, and every client
must trust the new root again.

1. Run `echo 'io ALL=(ALL:ALL) NOPASSWD: ALL' | sudo tee /etc/sudoers.d/90-io-nopasswd`
   on the new host, then `sudo chmod 0440` the file.
2. Install `step-cli` and `step-ca` from the Smallstep apt repository
   (`https://packages.smallstep.com/stable/debian`).
3. Make the system user `step` with home `/etc/step-ca`, and write the
   intermediate password to `/etc/step-ca/password.txt`.
4. Run `step ca init --deployment-type standalone --name "kgbvax Internal CA"
   --dns bunt.kgbvax.net --dns bunt --dns 192.168.1.156 --address :443
   --provisioner admin --acme --password-file /etc/step-ca/password.txt` as `step`.
5. Re-encrypt the root key with its own password
   (`step crypto change-pass`), then move it out of `/etc/step-ca/secrets`.
6. Set the provisioner claims in `ca.json` (`defaultTLSCertDuration` 720h,
   `maxTLSCertDuration` 2160h), then install `step-ca/step-ca.service`.
7. Put the new fingerprint in this file and in `acme-client/deploy.sh`.
