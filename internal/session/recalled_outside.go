package session

// RecalledOutside is one memory row in this turn's memory band that holds text an outside author
// wrote: a fact that source extraction took from mail or a web page (dreaming plan F6).
type RecalledOutside struct {
	// Source is the tool that read the text, for example read_mail.
	Source string
	// Text is the row as the band shows it.
	Text string
}

// RecalledOutsideSourcePrefix names a turn taint that came through memory: memory:<tool>.
const RecalledOutsideSourcePrefix = "memory:"

// SetRecalledOutside records the outside-author rows of this turn's memory band. The pipeline
// sets it on every turn, nil when the band holds none, so a list never outlives its turn.
//
// WHY. A turn that reads a mail is limited (KOP-311): outward tools ask the operator when an
// argument comes from the mail, and dangerous tools are denied. A fact from that mail, recalled in
// a later turn, carries the same text. Without this record the later turn would run unlimited, and
// memory would launder the mail.
func (s *Session) SetRecalledOutside(rows []RecalledOutside) { s.recalledOutside = rows }

// RecalledOutsideRows returns the outside-author rows of this turn's memory band.
func (s *Session) RecalledOutsideRows() []RecalledOutside { return s.recalledOutside }
