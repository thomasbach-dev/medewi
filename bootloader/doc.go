// Package bootloader runs one EEPROM restore session with the leva!
// bootloader: it waits for the idle banner, enters the bootloader menu,
// asks for an EEPROM upload and sends the image with XMODEM-CRC. Then it
// closes the connection, which brings the firmware back.
//
// Dial opens the connection to a bootloader port. Its one allowed caller
// is cmd/levarestore (decision 0009); no other code may dial a
// bootloader port. Restore takes the connection from its caller.
//
// The client writes three kinds of bytes, and no others: one CR LF (it
// resets the controller into the bootloader), one "e" (EEPROM upload),
// and the XMODEM frames and end of transfer of xmodem.Sender with
// NoCancel set. It never sends "q" and never a cancel.
package bootloader
