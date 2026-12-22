package main

import (
	"io"
	"strings"

	"github.com/spf13/pflag"
)

const helpHead = `usage: levarestore [--machine HOST:PORT] [--bootloader HOST:PORT]
                   [--timeout SPAN] [--wire-log FILE] [--firmware V]
                   [--yes] BACKUP

Touches: restore: the controller resets; the machine is away for about a
minute and comes back as after a power-on. Every run needs a yes.

levarestore sends the EEPROM image of a stored backup to the machine's
bootloader and then reads it back with MCm to prove that it arrived. It
refuses a backup that levabak check finds damaged, and it sends nothing
before the barista has said yes.

BACKUP is an *.mcm.hex file, or a directory that holds exactly one
backup. For a file, the *.mcu.txt file next to it (the same name stem,
named as medewictl settings backup names it) is checked against the image if it
is there. A directory's MCu file is checked against its MCm file too.

The firmware version comes from the file name; --firmware gives it for
a file whose name has no version, and a --firmware that differs from
the name's is refused. Once connected, levarestore compares it with the
machine's: a file for another version is refused then, and nothing is
sent. So choose a backup whose name carries the machine's version.

What a restore costs:
`

const helpBody = `
Each run needs the barista's yes, also a run again after a failure:
it asks every time. levarestore shows a summary and then asks, both on
the terminal (/dev/tty, not standard input):
  Type "restore" to go on:
When standard output is a pipe or a file, it gets the summary once the
answer is in.
Any other answer ends it, and nothing is sent. Without a terminal it
stops with exit 2. --yes answers the prompt for a caller that already
has her yes for this run (an agent asks first, every time). With --yes,
--machine must be given on the command line: the address from
MEDEWI_MACHINE_ADDR is not taken without a prompt. --yes skips no check.

The order of a restore:
  medewictl settings backup   a fresh backup of what the machine holds now
  levabak check BACKUP        is the image whole?
  medewictl machine release   medewid lets go of the machine (15 minutes or more)
  levarestore BACKUP          send the image and read it back
  medewictl machine reclaim   medewid takes the machine again
  medewictl settings backup   a backup of the restored state
  levabak diff OLD NEW        the new backup against the image

If it fails, the message says how far it got:
  not started         nothing was sent; the controller was not touched.
                      Fix the cause and run the same command again.
                      "Another client holds the machine": the tool saw
                      a report stream or display frames on the
                      machine's line, which only another client
                      causes. It sent nothing, and connecting alone
                      changes nothing on the machine.
  reset only          the controller was reset, but no block was sent. It
                      comes back with its old settings after about a
                      minute. You can run this again (it asks for the
                      yes again).
  partly written      some blocks were sent: the EEPROM may hold part of
                      the image. Run the same command again now (it asks
                      for the yes again). Do not reclaim, and do not
                      change settings by hand.
  sent, but not verified
                      the image was sent, but no good MCm came back in
                      time. If the machine is back: medewictl machine reclaim,
                      then medewictl settings backup and levabak diff against the
                      image. If not: the runbook's section "The
                      controller does not come back after closing".
  read-back differs   the image was sent, but MCm reads back other bytes.
                      One row per difference names the entry, then:
                      "Only counters differ": the settings are as sent;
                      exit 1 all the same. "More than counters differ":
                      run the same command again (it asks for the yes
                      again); if it differs again, restore by hand.

Flags:
`

const helpTail = `
Examples (D=private/backups, where medewictl settings backup wrote):
  levarestore "$D"/2026-11-10T094200Z_3.2.mcm.hex   # asks, then restores
  levarestore --machine HOST:23 --yes "$D"/2026-11-10T094200Z_3.2.mcm.hex
                                       # the yes was given before (an agent asks first)
  levarestore --wire-log private/restore.wire "$D"  # D's one backup, the session kept

Environment: MEDEWI_MACHINE_ADDR is the default of --machine, not taken
with --yes.

Exit codes: 0 restored and read back identical; 1 anything failed or was
refused (the message says whether the controller was touched); 2 wrong
usage, also no terminal without --yes, and --yes without --machine.

The restore by hand, and what to do when this command cannot help:
docs/runbooks/eeprom-restore.md.
`

// usage prints the help with the flags of fs.
func usage(w io.Writer, fs *pflag.FlagSet) {
	_, _ = io.WriteString(w, helpHead+indent(costText)+helpBody+fs.FlagUsages()+helpTail)
}

// indent puts two spaces before each line of s.
func indent(s string) string {
	return "  " + strings.ReplaceAll(strings.TrimSuffix(s, "\n"), "\n", "\n  ") + "\n"
}
