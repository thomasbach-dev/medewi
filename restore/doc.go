// Package restore runs one EEPROM restore with the leva! bootloader and
// compares the image sent with the image read back (decision 0009).
//
// It is the only code outside tests that calls bootloader.Dial: every
// byte to the bootloader port (2323) goes through Send, and so through
// bootloader.Restore. Send writes nothing itself. Its callers are
// cmd/levarestore and the daemon's apply; each asks for the barista's
// yes before it calls Send.
package restore
