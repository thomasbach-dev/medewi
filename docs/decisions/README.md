# Decision records

Significant decisions, one file each, numbered in the order they were made.
Format: context → decision → consequences. A decision is changed by adding a
new record that supersedes it, not by editing history.

| # | Decision |
|---|----------|
| [0001](0001-build-on-leva-firmware.md) | Build on the leva! firmware |
| [0002](0002-daemon-owns-machine-and-data.md) | One always-on daemon owns machine and data |
| [0003](0003-mono-repo.md) | Mono-repo |
| [0004](0004-go.md) | Go, with pure-Go dependencies |
| [0005](0005-thin-clients.md) | Thin clients; phone deployment modes deferred |
| [0006](0006-raw-log-access-via-ssh.md) | Raw-log access stays with ssh, not the daemon API |
| [0007](0007-settings-write-mechanisms.md) | Write paths to explore: serial menu and EEPROM restore |
| [0008](0008-manual-restore-probe.md) | A person may restore a fresh backup by the vendor procedure |
| [0009](0009-bootloader-access.md) | medewi may restore an EEPROM image through the bootloader |
| [0010](0010-recipe-data-model.md) | The recipe data model: a recipe per batch and drink, in versions |
