package coord

import "testing"

func TestJoinStringRoundTrip(t *testing.T) {
	in := JoinString{
		Server:  "https://api.caleidoscode.io",
		Channel: "proj/coord",
		Secret:  "abcdefghijklmnopqrstuvwxyz234567",
	}
	tok := in.Encode()
	if tok[:5] != "cdt1:" {
		t.Fatalf("token missing prefix: %q", tok)
	}
	out, err := DecodeJoinString(tok)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out != in {
		t.Fatalf("round-trip mismatch: %+v vs %+v", out, in)
	}
}

func TestDecodeJoinStringRejectsGarbage(t *testing.T) {
	cases := []string{
		"",
		"hello",
		"cdt1:not-base64!!",
		"cdt1:" + "", // empty payload
	}
	for _, c := range cases {
		if _, err := DecodeJoinString(c); err == nil {
			t.Fatalf("expected error for %q", c)
		}
	}
}

func TestDecodeJoinStringRequiresChannelAndSecret(t *testing.T) {
	// A well-formed token missing the secret must be rejected.
	partial := JoinString{Server: "s", Channel: "c"}.Encode()
	if _, err := DecodeJoinString(partial); err == nil {
		t.Fatal("expected error for join string without a secret")
	}
}
