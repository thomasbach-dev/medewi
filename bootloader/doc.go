// Package bootloader runs one EEPROM restore session with the leva!
// bootloader: it waits for the idle banner, enters the bootloader menu,
// asks for an EEPROM upload and sends the image with XMODEM-CRC. Then it
// closes the connection, which brings the firmware back.
//
// The package never dials. The caller hands in the connection, and who
// may open it is the caller's decision. Nothing may connect this package
// to a real machine before the decision record of #87 allows it.
//
// The client writes three kinds of bytes, and no others: one CR LF (it
// resets the controller into the bootloader), one "e" (EEPROM upload),
// and the XMODEM frames and end of transfer of xmodem.Sender with
// NoCancel set. It never sends "q" and never a cancel.
package bootloader
