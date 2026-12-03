package main

import (
	"io"
	"strings"

	"github.com/spf13/pflag"
)

const helpHead = `usage: levarestore [--machine HOST:PORT] [--bootloader HOST:PORT]
                   [--timeout SPAN] [--wire-log FILE] [--firmware V]
                   [--yes] BACKUP

levarestore sends the EEPROM image of a stored backup to the machine's
bootloader and then reads it back with MCm to prove that it arrived. It
refuses a backup that levabak check finds damaged, and it sends nothing
before the barista has said yes.

BACKUP is an *.mcm.hex file, or a directory that holds exactly one
backup. For a file, the *.mcu.txt file next to it (the same name stem,
named as medewictl backup names it) is checked against the image if it
is there. A directory's MCu file is checked against its MCm file too. The firmware version comes from the
file name; --firmware gives it for a file whose name has no version,
and a --firmware that differs from the name's is refused.

What a restore costs:
`

const helpBody = `
Each run needs the barista's yes. levarestore prints a summary and then
asks on the terminal (/dev/tty, not standard input):
  Type "restore" to go on:
Any other answer ends it, and nothing is sent. Without a terminal it
stops with exit 2. --yes answers the prompt for a caller that already
has her yes for this run (an agent asks first, every time). With --yes,
--machine must be given on the command line: the address from
MEDEWI_MACHINE_ADDR is not taken without a prompt. --yes skips no check.

The order of a restore:
  medewictl backup        a fresh backup of what the machine holds now
  levabak check BACKUP    is the image whole?
  medewictl release       medewid lets go of the machine (15 minutes or more)
  levarestore BACKUP      send the image and read it back
  medewictl reclaim       medewid takes the machine again
  medewictl backup        a backup of the restored state
  levabak diff OLD NEW    the new backup against the image

If it fails, the message says how far it got:
  not started         nothing was sent; the controller was not touched.
                      Fix the cause and run the same command again.
  reset only          the controller was reset, but no block was sent. It
                      comes back with its old settings after about a
                      minute. Run the same command again.
  partly written      some blocks were sent: the EEPROM may hold part of
                      the image. Run the same command again until the
                      read-back is identical. Do not use the machine
                      before that.
  sent, but not verified
                      the image was sent, but no good MCm came back in
                      time. If the machine is back: medewictl reclaim,
                      then medewictl backup and levabak diff against the
                      image. If not: the runbook's section "The
                      controller does not come back after closing".
  read-back differs   the image was sent, but MCm reads back other bytes.
                      A difference in counters only is fine. If more
                      than counters differ, run the same command again;
                      if it differs again, follow the runbook.

Flags:
`

const helpTail = `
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
