package tpdu

import "testing"

const amlText = `A"ML=1;lt=+54.76397;lg=-0.18305;rd=50;top=20130717141935;lc=90;pm=W`

func amlSubmit(t *testing.T, udhi bool, dcs, udl byte, ud []byte) []byte {
	t.Helper()

	b, err := Submit{
		Destination:      Address{NumberingPlan: NumberingPlanISDN, Digits: "999"},
		UserDataHeader:   udhi,
		DataCodingScheme: dcs,
		UserDataLength:   udl,
		UserData:         ud,
	}.Encode()
	if err != nil {
		t.Fatal(err)
	}

	return b
}

func packBigEndian(septets []byte) []byte {
	out := make([]byte, (len(septets)*7+7)/8)

	for i, s := range septets {
		for k := range 7 {
			if s>>(6-k)&1 == 1 {
				bit := i*7 + k
				out[bit/8] |= 1 << (7 - bit%8)
			}
		}
	}

	return out
}

func TestIsAML(t *testing.T) {
	septets, ok := GSM7Septets(amlText)
	if !ok {
		t.Fatal("not GSM 7-bit")
	}

	port := []byte{0x06, 0x05, 0x04, 0x13, 0x88, 0x00, 0x00}
	_, little := PackSeptets(nil, septets)
	big := packBigEndian(septets)

	gsmUDL, gsmUD := PackSeptets(nil, septets)
	headerUDL, headerUD := PackSeptets(port, septets)

	ucs2 := []byte{}
	for _, r := range amlText {
		ucs2 = append(ucs2, byte(r>>8), byte(r))
	}

	near := []byte(`a"ml=1;lt=+54.76397`)
	nearSeptets, _ := GSM7Septets(string(near))
	nearUDL, nearUD := PackSeptets(nil, nearSeptets)

	for name, c := range map[string]struct {
		tpdu []byte
		want bool
	}{
		"GSM 7-bit":                         {amlSubmit(t, false, 0x00, gsmUDL, gsmUD), true},
		"GSM 7-bit with a port":             {amlSubmit(t, true, 0x00, headerUDL, headerUD), true},
		"UCS-2":                             {amlSubmit(t, false, 0x08, byte(len(ucs2)), ucs2), true},
		"8-bit, packed 7-bit":               {amlSubmit(t, true, 0x04, byte(len(port)+len(little)), append(append([]byte{}, port...), little...)), true},
		"8-bit, packed 7-bit, big endian":   {amlSubmit(t, true, 0x04, byte(len(port)+len(big)), append(append([]byte{}, port...), big...)), true},
		"8-bit, unpacked text":              {amlSubmit(t, true, 0x04, byte(len(port)+len(amlText)), append(append([]byte{}, port...), amlText...)), true},
		"lowercase header":                  {amlSubmit(t, false, 0x00, nearUDL, nearUD), false},
		"an ordinary text":                  {amlSubmit(t, false, 0x04, 4, []byte("help")), false},
		"a header that is not at the start": {amlSubmit(t, false, 0x08, 4, []byte{0, 'x', 0, 'A'}), false},
		"not a TPDU":                        {[]byte{0x01}, false},
	} {
		if got := IsAML(c.tpdu); got != c.want {
			t.Errorf("%s: IsAML = %t, want %t", name, got, c.want)
		}
	}
}
