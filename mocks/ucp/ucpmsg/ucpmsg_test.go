package ucpmsg

import (
	"bufio"
	"bytes"
	"errors"
	"strings"
	"testing"
)

func sampleSubmit() Message {
	f := make([]string, 21)
	f[0], f[1], f[18], f[20] = "0000000001", "0000000002", "3", EncodeText("hello")
	return Message{TRN: 7, Kind: Operation, Op: OpSubmit, Fields: f}
}

func TestPackThenUnpackRoundTrips(t *testing.T) {
	want := sampleSubmit()
	frame := want.Pack()
	if frame[0] != STX || frame[len(frame)-1] != ETX || bytes.IndexByte(frame, '\n') >= 0 {
		t.Fatalf("frame %q: want STX first, ETX last and no line feed", frame)
	}
	got, err := Unpack(frame)
	if err != nil {
		t.Fatal(err)
	}
	if got.TRN != want.TRN || got.Kind != want.Kind || got.Op != want.Op || strings.Join(got.Fields, "/") != strings.Join(want.Fields, "/") {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// LEN counts every character between STX and ETX and the checksum is the low byte of the sum of the
// characters before it: both are worked here by hand on a frame small enough to add up.
func TestLengthAndChecksumByHand(t *testing.T) {
	m := Message{TRN: 1, Kind: Result, Op: 31, Fields: []string{"A", "", ""}}
	body := string(m.Body())
	const wantPayload = "01/00020/R/31/A///"
	if !strings.HasPrefix(body, wantPayload) || len(body) != 20 {
		t.Fatalf("body %q: want prefix %q and 20 characters", body, wantPayload)
	}
	sum := 0
	for _, c := range []byte(wantPayload) {
		sum += int(c)
	}
	if got, want := body[len(wantPayload):], strings.ToUpper(string([]byte{"0123456789abcdef"[(sum&0xFF)>>4], "0123456789abcdef"[sum&0xF]})); got != want {
		t.Errorf("checksum %q, want %q (sum %d)", got, want, sum)
	}
}

func TestUnpackRefusesEachFaultOnItsOwn(t *testing.T) {
	good := sampleSubmit().Pack()
	flip := func(i int) []byte {
		b := append([]byte(nil), good...)
		b[i] ^= 0x01
		return b
	}
	cases := []struct {
		name  string
		frame []byte
		want  error
	}{
		{"altered character", flip(16), ErrChecksum},
		{"altered checksum", flip(len(good) - 2), ErrChecksum},
		{"no start byte", good[1:], ErrSyntax},
		{"no end byte", good[:len(good)-1], ErrSyntax},
		{"length lies", bytes.Replace(good, []byte("/00"), []byte("/01"), 1), ErrSyntax},
		{"empty", nil, ErrSyntax},
	}
	for _, c := range cases {
		if _, err := Unpack(c.frame); !errors.Is(err, c.want) {
			t.Errorf("%s: error %v, want %v", c.name, err, c.want)
		}
	}
	if _, err := Unpack(good); err != nil {
		t.Errorf("the unaltered frame is refused: %v", err)
	}
}

// A checksum fault still hands back the header, so the answer can carry the sender's transaction number.
func TestChecksumFaultKeepsTheHeader(t *testing.T) {
	b := sampleSubmit().Pack()
	b[len(b)-2] ^= 0x01
	m, err := Unpack(b)
	if !errors.Is(err, ErrChecksum) || m.TRN != 7 || m.Op != OpSubmit {
		t.Errorf("got %+v, %v; want TRN 7, op 51 and ErrChecksum", m, err)
	}
}

func TestReadFrameSplitsAStreamAtEndBytes(t *testing.T) {
	a, b := sampleSubmit(), Message{TRN: 8, Kind: Operation, Op: OpAlert, Fields: []string{"0000000001", "0539"}}
	stream := append(append([]byte("noise"), a.Pack()...), b.Pack()...)
	r := bufio.NewReader(bytes.NewReader(stream))
	for i, want := range []int{7, 8} {
		f, err := ReadFrame(r)
		if err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
		if m, err := Unpack(f); err != nil || m.TRN != want {
			t.Errorf("frame %d: %+v, %v; want TRN %d", i, m, err, want)
		}
	}
	if _, err := ReadFrame(r); err == nil {
		t.Error("a third read must fail at the end of the stream")
	}
}

func TestReadFrameRefusesAnEndlessFrame(t *testing.T) {
	r := bufio.NewReader(bytes.NewReader(append([]byte{STX}, bytes.Repeat([]byte("x"), MaxFrame+10)...)))
	if _, err := ReadFrame(r); !errors.Is(err, ErrSyntax) {
		t.Errorf("error %v, want ErrSyntax", err)
	}
}

func TestTextHex(t *testing.T) {
	if got := EncodeText("Az 9"); got != "417A2039" {
		t.Errorf("EncodeText = %q", got)
	}
	if s, err := DecodeText("417A2039"); err != nil || s != "Az 9" {
		t.Errorf("DecodeText = %q, %v", s, err)
	}
	for _, bad := range []string{"4", "ZZ", "0A", "FF"} {
		if _, err := DecodeText(bad); err == nil {
			t.Errorf("DecodeText(%q) accepted", bad)
		}
	}
}
