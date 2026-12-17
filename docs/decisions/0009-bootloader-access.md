# 0009 — medewi may restore an EEPROM image through the bootloader

Date: 2026-12-02. Status: accepted. Replaces point 5 and the last
sentence of point 1 ("This is the only allowed contact with port 2323")
of [decision 0008](0008-manual-restore-probe.md). Points 1 to 4 of 0008
now govern the restore by hand only; a restore by medewi code follows
this record.

## Context

[Decision 0007](0007-settings-write-mechanisms.md) names the EEPROM
restore as write path B: the bootloader on port 2323 takes a whole
image over XMODEM. [Decision 0008](0008-manual-restore-probe.md) let a
person do that by hand, with a terminal program, and kept all medewi
code and all agents away from the port.

Since then the path is understood well enough. Seven sessions by hand
on the machine showed the menu, the prompt, the timing and what the
machine does afterwards ([machine-behaviour.md](../machine-behaviour.md),
"Bootloader port"). The simulator serves a bootloader port built from
those sessions. The client `bootloader/` is tested against it.

Restoring an image is also how medewi will change settings: from the
web interface, or from an agent that edits a profile. So a restore has
to become an ordinary, careful operation, and not a forbidden one.

The first tool is `levarestore`
([design](../superpowers/specs/2026-12-02-levarestore-design.md)): it
sends a stored backup's image and reads it back. This record sets the
conditions for all bootloader access by medewi code, so a later feature
needs no further record.

## Decision

medewi code may send an EEPROM image to the bootloader. These points
hold for every restore:

1. **One client.** Every byte to the bootloader comes from
   `bootloader.Restore`: one CR LF, one `e`, and the XMODEM transfer.
   Nothing else in the repo writes to port 2323. `leva.Dial` keeps
   refusing the port, and the simulator keeps its tripwire.
2. **A checked image.** The image passed the checks of `levabak check`
   and fits the machine's firmware version. No flag skips a check.
3. **A read-back.** After every transfer that was acknowledged in full,
   `MCm` is read and compared with the image sent. After a failed
   transfer the image is restored again. In medewid's apply the
   barista starts that restore (a retry or a rollback), not medewid:
   medewid never resets the controller by itself, also not after a
   failure.
4. **The barista decides when.** A restore resets the controller. The
   machine is away for about a minute and comes back as after a
   power-on: it heats, and cold mode is lost. So each run needs her
   yes. How she gives it depends on the way in: the prompt of
   `levarestore`, a confirmation in the web interface, or a yes to an
   agent.
5. **An agent asks first, every time.** It says which image, what
   changes, and what the restore costs (point 4), and waits for the
   yes. Then it may run the command itself, with `--yes`. A yes covers
   one run.

**Who may call the client.** Two callers, both through the package
`restore/`, which is the one caller of `bootloader.Dial`:

- `levarestore` (`cmd/levarestore`), run by a person or by an agent
  after point 5.
- medewid's apply (`medewictl settings apply`,
  [design](../superpowers/specs/2026-12-04-medewid-apply-design.md)),
  added by the PR that built it, with the operator's approval of its
  design. It meets the five points like this:
  1. One client: medewid sends through `restore/` and so through
     `bootloader.Restore`. It writes no byte to the bootloader port
     itself.
  2. A checked image: the plan takes a fresh `MCu` and `MCm` and checks
     them as `levabak check` does; the confirm takes `MCm` again and
     refuses when the settings changed since the plan. Only entries
     that `backup.Layout.Set` takes can change, and only to a value in
     the range the menu offers where the layout knows one (issue #117;
     an override lets the plan through, marked in it).
  3. A read-back: after every transfer that was acknowledged, medewid
     reads `MCm` and compares it with the image sent, then reads `MCu`.
     A result that is not verified leaves the apply open; the barista
     starts the next restore (point 3 above).
  4. The barista decides when: two steps. The plan shows every change
     and the cost; the confirm names the plan's id. A retry and a
     rollback each need their own yes.
  5. An agent asks first: the rule in `CLAUDE.md` covers
     `medewictl settings apply` with `--confirm`, `--retry` and `--rollback`, and
     the committed Claude Code settings carry "ask" rules for them.

**The first runs.** Until the tool had restored and read back an image
on the machine once, the operator ran it at the terminal, with the
prompt, and agents did not use `--yes` against the machine. That first
run happened on 2026-12-04: a fresh, unedited backup, read back
identical ([machine-behaviour.md](../machine-behaviour.md), section
"Bootloader port (2323)"). The condition is met, and `CLAUDE.md` no
longer carries it for `levarestore`. medewid's apply has its own first
run: until it is recorded, `CLAUDE.md` says that agents do not use
`medewictl settings apply` with `--yes` against the machine.

## Consequences

- The hard rule changes its wording where it said "nothing, ever":
  `CLAUDE.md`, `docs/use-cases.md`, `docs/deployment.md`,
  `docs/architecture.md`, the capture runbook and the README. It now
  says: bytes go to port 2323 only through `bootloader.Restore`, under
  this record. `CLAUDE.md` has point 5 as a hard rule of its own.
- The restore by hand of decision 0008 stays as the fallback, in
  [runbooks/eeprom-restore.md](../runbooks/eeprom-restore.md). The
  runbook now starts with `levarestore`.
- Risks we accept, as in decision 0008:
  - Each restore resets the controller: heating stops, a running
    program ends, cold mode is lost.
  - A transfer that fails can leave a partly written image. The
    firmware may then show factory defaults. The way back is the same
    restore again.
  - An old image brings back old counters and the old saved setpoint.
    The check does not stop that; the barista chooses the image.
- The client closes the connection right after the last
  acknowledgement. The sessions by hand waited 30 s or more first. The
  first run of `levarestore` on the machine (2026-12-04) showed that
  the early close works: the read-back was identical.
- That an agent asks first is a rule, not a lock. Three things stand
  behind it: a permission rule of the kind "ask" for `levarestore`
  (and for `medewictl settings apply` with `--confirm`, `--retry`, `--rollback`
  or `--close`) in the committed Claude Code settings, the address
  that `levarestore --yes` wants on the command line, and medewid
  itself, which holds the machine in normal operation. A restore that nobody prepared with
  `medewictl machine release` stops at "another client holds the machine".
