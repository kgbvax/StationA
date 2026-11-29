---
title: "bwpc drops off the tailnet after a reboot with no user logon"
module: bwpc (Windows shack PC)
date: 2026-11-29
problem_type: integration_issue
component: infrastructure
severity: medium
symptoms:
  - "RDP from the Mac Windows App to bwpc over Tailscale times out"
  - "tailscale status on the Mac shows bwpc offline, last seen some minutes ago"
  - "On bwpc, tailscale status prints 'Tailscale is starting. Please wait.' and 'unexpected state: NoState'"
  - "bwpc answers ping and port 3389 on the LAN (192.168.1.197) from scmino"
root_cause: config_error
resolution_type: config_change
related_components:
  - winpc-power-bridge
tags:
  - tailscale
  - bwpc
  - rdp
  - windows
  - unattended
  - reboot
---

# bwpc drops off the tailnet after a reboot with no user logon

## Problem

After bwpc rebooted (2026-11-29, 11:39) and nobody logged on, Tailscale on bwpc stayed logged out. The Mac could not reach bwpc over the tailnet, so RDP through the Windows App failed. Windows, RDP, and sshd on bwpc were running.

## Symptoms

- On the Mac, `tailscale ping bwpc` times out, and `nc -vz bwpc 3389` times out.
- On the Mac, `tailscale status` lists bwpc as `offline, last seen 20m ago`.
- From scmino, `192.168.1.197` answers ping, and ports 3389, 445, and 22 are open.
- On bwpc, the service is `RUNNING`, but `tailscale status` prints `unexpected state: NoState`.
- The Tailscale service log in `C:\ProgramData\Tailscale\Logs\` alternates `NoState -> NeedsLogin` and `NeedsLogin -> NoState` with `authRoutine: loggedIn=false`. It also shows `health(warnable=login-state): error: You are logged out.`
- `query user` on bwpc prints `Kein Benutzer vorhanden` (no user session).

## What Didn't Work

- A restart of the Tailscale service (`Restart-Service Tailscale -Force`) changed nothing. The service came back in the same `NoState` state. The service was never the fault.
- The `fetch control key ... context canceled` lines in the log look like a network fault, but they are not. `tailscale netcheck` on bwpc showed working UDP, IPv4, IPv6, and DERP latencies. The control request is canceled because no profile is loaded.
- The ports from the Mac to `192.168.1.197` are not a fallback. The Mac is not on the shack LAN, and scmino does not advertise a subnet route for 192.168.1.0/24.

## Solution

Set Tailscale on bwpc to unattended mode. This was done over SSH through scmino, as the bwpc user `iotte` (an admin account, high integrity):

```bash
ssh -J io@scmino iotte@192.168.1.197 \
  'powershell -NoProfile -Command "& \"C:\Program Files\Tailscale\tailscale.exe\" set --unattended=true"'
```

Results after the change: bwpc reports `WantRunning: true`, `LoggedOut: false`, and `ForceDaemon: true` in `tailscale debug prefs`. The Mac gets a pong from bwpc, and port 3389 connects. A reboot test with no logon was not done.

If unattended mode is not wanted, the workaround is an RDP logon through an SSH tunnel on scmino. The logon starts the Tailscale GUI and loads the profile:

```bash
ssh -N -L 13389:192.168.1.197:3389 io@scmino
```

Then connect the Windows App to `localhost:13389`.

## Why This Works

On Windows, Tailscale without unattended mode attaches the profile to the Windows user who logged in. The service loads the profile only while that user has a session or a LocalAPI client. After a reboot with no logon, no owner is connected, so the service sits in `NeedsLogin`/`NoState` and never joins the tailnet. Before 11:39 the profile worked because the user was logged on. The log shows normal traffic with scmino until 11:33.

Unattended mode (`ForceDaemon` in the prefs) lets the service keep the profile loaded at boot, with no user session. The log also showed this: a `tailscale status` call over SSH as `iotte` briefly moved the state to `NoState (WantRunning=true)`, and the state went back to `NeedsLogin` when the CLI exited. Because an SSH session as the profile owner counts as the owner, `tailscale set --unattended=true` over SSH worked with no desktop logon.

## Prevention

- After a Tailscale reinstall or reset on bwpc, set `tailscale set --unattended=true` again, and make sure that `tailscale debug prefs` shows `"ForceDaemon": true`.
- A reboot with no logon also stops the winpc-power-bridge, because it runs at logon via Task Scheduler (`winpc-power-bridge/CLAUDE.md`). On 2026-11-29 no `winpc-power-bridge.exe` process ran after the reboot. So `power/shack-pc` goes offline, and powerseq reads that as asleep. Unattended Tailscale does not fix this part.
- This fault is different from the Modern Standby fault in `winpc-power-bridge/CLAUDE.md` ("Tailscale after a resume"). In that fault bwpc is logged in and Tailscale is paused after a wake. If bwpc is offline on the tailnet, first run `query user` on bwpc to tell the two apart.

## Notes on remote access to bwpc

- sshd on bwpc runs commands through the German `cmd.exe`. Nested quotes for PowerShell break easily. In this session, the `%` alias for `ForEach-Object` failed, and a long `-EncodedCommand` payload gave no output. For more than one line, copy a `.ps1` file with `scp -J io@scmino` and run `powershell -NoProfile -ExecutionPolicy Bypass -File <name>.ps1`. Redirect the output to a local file, because some runs printed nothing to the pipe.
- The Tailscale log files are open for writing by the service. Read them with `[IO.File]::Open($path, "Open", "Read", "ReadWrite")` and a `StreamReader`, which worked in this session.
- scmino has no SSH private key for bwpc. Use the Mac key with `-J io@scmino`.
