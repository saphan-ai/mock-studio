// Package ucpmsg is the wire codec of EMI-UCP, the message protocol short message centres speak
// over a TCP connection, version 4.6. A message is one frame: a start byte (STX, 0x02), the
// header and data fields each followed by "/", a two-digit hex checksum, and an end byte (ETX,
// 0x03). There is no line feed anywhere.
//
//	STX TRN/LEN/O|R/OT/field/field/.../CS ETX
//
// TRN is a two-digit transaction number, LEN the five-digit count of the characters between STX
// and ETX, O an operation and R its result, OT the two-digit operation type. CS is the low eight
// bits of the sum of every character from after STX up to the checksum, in upper-case hex.
// The codec follows the public EMI-UCP specification as the mock's author read it; it was not
// checked against the specification document itself.
package ucpmsg

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Frame delimiters.
const (
	STX byte = 0x02
	ETX byte = 0x03
)

// Operation types the mock knows.
const (
	OpAlert        = 31 // alert: a client says a handset is reachable again
	OpSubmit       = 51 // submit short message
	OpDeliver      = 52 // deliver short message (towards a handset; never sent by this mock)
	OpNotification = 53 // delivery notification
	OpSession      = 60 // session management: opens a session
)

// Message kinds, the O/R field.
const (
	Operation byte = 'O'
	Result    byte = 'R'
)

// Acknowledgement markers, the first data field of a result.
const (
	Ack  = "A"
	Nack = "N"
)

// Limits of the format.
const (
	MaxTRN      = 99    // two digits
	MaxFrame    = 8192  // a frame longer than this is refused unread; real messages stay well under 1 KB
	headerParts = 4     // TRN, LEN, O/R, OT
	checkLen    = 2     // checksum digits
	lenDigits   = 5     // LEN is five digits
	maxLenValue = 99999 // what five digits hold
)

// Errors a frame can have; each is the protocol's own reason a message is refused.
var (
	ErrChecksum = errors.New("checksum does not match the frame")
	ErrSyntax   = errors.New("frame is not a well-formed UCP message")
)

// Message is one decoded frame. Fields are the data fields after the header, in order.
type Message struct {
	TRN    int
	Kind   byte // Operation or Result
	Op     int
	Fields []string
}

// Field returns data field n (1-based, as the specification numbers them), or "" when absent.
func (m Message) Field(n int) string {
	if n < 1 || n > len(m.Fields) {
		return ""
	}
	return m.Fields[n-1]
}

// Checksum is the two-digit hex checksum of the characters between STX and the checksum.
func Checksum(b []byte) string {
	var sum int
	for _, c := range b {
		sum += int(c)
	}
	return fmt.Sprintf("%02X", sum&0xFF)
}

// Body renders the message as the text between STX and ETX, checksum included.
func (m Message) Body() []byte {
	var rest strings.Builder
	rest.WriteString(fmt.Sprintf("%c/%02d/", m.Kind, m.Op))
	for _, f := range m.Fields {
		rest.WriteString(f)
		rest.WriteByte('/')
	}
	// LEN counts every character between STX and ETX: "TRN/LEN/" (9), the rest, the checksum.
	total := len("00/00000/") + rest.Len() + checkLen
	head := fmt.Sprintf("%02d/%0*d/", m.TRN, lenDigits, total)
	payload := head + rest.String()
	return []byte(payload + Checksum([]byte(payload)))
}

// Pack renders the message as one frame.
func (m Message) Pack() []byte {
	return append(append([]byte{STX}, m.Body()...), ETX)
}

// Unpack decodes one frame, STX and ETX included. A frame whose characters are intact but whose
// checksum is wrong returns the message with ErrChecksum, so the caller can still answer on its
// transaction number; any other fault returns a zero message and ErrSyntax.
func Unpack(frame []byte) (Message, error) {
	if len(frame) < 2 || frame[0] != STX || frame[len(frame)-1] != ETX {
		return Message{}, fmt.Errorf("%w: no start and end byte", ErrSyntax)
	}
	body := frame[1 : len(frame)-1]
	if len(body) < checkLen+1 {
		return Message{}, fmt.Errorf("%w: too short", ErrSyntax)
	}
	payload, check := body[:len(body)-checkLen], string(body[len(body)-checkLen:])
	if !bytes.HasSuffix(payload, []byte("/")) {
		return Message{}, fmt.Errorf("%w: the last field is not closed by a slash", ErrSyntax)
	}
	parts := strings.Split(string(payload[:len(payload)-1]), "/")
	if len(parts) < headerParts {
		return Message{}, fmt.Errorf("%w: the header has %d parts, want %d", ErrSyntax, len(parts), headerParts)
	}
	m, err := parseHeader(parts[:headerParts], len(body))
	if err != nil {
		return Message{}, err
	}
	m.Fields = parts[headerParts:]
	if Checksum(payload) != check {
		return m, ErrChecksum
	}
	return m, nil
}

func parseHeader(h []string, bodyLen int) (Message, error) {
	trn, ok1 := digits(h[0], 2)
	length, ok2 := digits(h[1], lenDigits)
	op, ok3 := digits(h[3], 2)
	if !ok1 || !ok2 || !ok3 || len(h[2]) != 1 || (h[2][0] != Operation && h[2][0] != Result) {
		return Message{}, fmt.Errorf("%w: the header %q is not TRN/LEN/O|R/OT", ErrSyntax, strings.Join(h, "/"))
	}
	if length != bodyLen {
		return Message{}, fmt.Errorf("%w: LEN says %d characters, the frame holds %d", ErrSyntax, length, bodyLen)
	}
	return Message{TRN: trn, Kind: h[2][0], Op: op}, nil
}

func digits(s string, n int) (int, bool) {
	if len(s) != n {
		return 0, false
	}
	v, err := strconv.Atoi(s)
	return v, err == nil && v >= 0 && !strings.ContainsAny(s, "+-")
}

// ReadFrame reads the next frame from r: bytes before a start byte are skipped, and the frame
// ends at the first end byte. A frame past MaxFrame bytes is an error: ReadFrame returns the
// bytes read so far (at most MaxFrame+1) together with that syntax error.
func ReadFrame(r *bufio.Reader) ([]byte, error) {
	if _, err := r.ReadBytes(STX); err != nil {
		return nil, err
	}
	frame := []byte{STX}
	for {
		b, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		frame = append(frame, b)
		if b == ETX {
			return frame, nil
		}
		if len(frame) > MaxFrame {
			return frame, fmt.Errorf("%w: more than %d bytes without an end byte", ErrSyntax, MaxFrame)
		}
	}
}

// WriteFrame writes one message as a frame.
func WriteFrame(w io.Writer, m Message) error {
	_, err := w.Write(m.Pack())
	return err
}

// Hex text: the alphanumeric and password fields carry characters as two hex digits each.

// EncodeText renders s as the hex form text fields use.
func EncodeText(s string) string {
	return strings.ToUpper(fmt.Sprintf("%x", s))
}

// DecodeText reads the hex form of a text field. Odd length, a non-hex digit and a byte outside
// printable ASCII are refused.
func DecodeText(h string) (string, error) {
	if len(h)%2 != 0 {
		return "", errors.New("text field has an odd number of hex digits")
	}
	out := make([]byte, 0, len(h)/2)
	for i := 0; i < len(h); i += 2 {
		v, err := strconv.ParseUint(h[i:i+2], 16, 8)
		if err != nil || v < 0x20 || v > 0x7E {
			return "", fmt.Errorf("text field holds %q, which is not a printable character in hex", h[i:i+2])
		}
		out = append(out, byte(v))
	}
	return string(out), nil
}
