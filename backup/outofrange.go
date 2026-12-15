package backup

// OutOfRange lists the entries of img whose value lies outside their
// Range, in the image's order: the values a backup already holds that
// Set would refuse. It uses the check of Set (checkRange), so a range's
// "off" value is inside, and an entry without a range is never listed.
func (l Layout) OutOfRange(img []byte) []*RangeError {
	var out []*RangeError
	for _, e := range l.At(img) {
		if e.MCuPath == "" {
			continue
		}
		raw, _, ok := e.Decode(img)
		if !ok {
			continue
		}
		if re := l.checkRange(e, e.MCuPath, raw); re != nil {
			out = append(out, re)
		}
	}
	return out
}
