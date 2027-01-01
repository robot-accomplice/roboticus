package channel

import (
	"testing"

	"roboticus/internal/mail"
)

func TestCombineSenderAuth(t *testing.T) {
	provPass := mail.AuthResults{Found: true, DMARC: "pass", HeaderFromDomain: "example.com"}
	localPass := []DKIMResult{{Status: DKIMPass, Domain: "example.com"}}
	from := "Alice <alice@Example.com>"

	tests := []struct {
		name     string
		from     string
		provider mail.AuthResults
		local    []DKIMResult
		want     bool
	}{
		{"provider pass + local pass", from, provPass, localPass, true},
		{"subdomain signer aligns", from, provPass, []DKIMResult{{Status: DKIMPass, Domain: "mail.example.com"}}, true},
		{"provider pass + local fail", from, provPass, []DKIMResult{{Status: DKIMFail, Domain: "example.com"}}, false},
		{"provider fail + local pass", from, mail.AuthResults{Found: true, DMARC: "fail", HeaderFromDomain: "example.com"}, localPass, false},
		{"provider missing", from, mail.AuthResults{}, localPass, false},
		{"local missing", from, provPass, []DKIMResult{{Status: DKIMNone}}, false},
		{"local nil", from, provPass, nil, false},
		{"local l= downgrade", from, provPass, []DKIMResult{{Status: DKIMNone, Domain: "example.com", BodyLengthLimited: true}}, false},
		{"provider evaluated a different header.from", from, mail.AuthResults{Found: true, DMARC: "pass", HeaderFromDomain: "evil.example"}, localPass, false},
		{"provider gave no header.from", from, mail.AuthResults{Found: true, DMARC: "pass"}, localPass, false},
		{"valid signature by an unrelated domain", from, provPass, []DKIMResult{{Status: DKIMPass, Domain: "attacker.example"}}, false},
		{"a domain that merely ends with the same letters does not align", from, provPass, []DKIMResult{{Status: DKIMPass, Domain: "notexample.com"}}, false},
		{"unparseable From", "not an address", provPass, localPass, false},
		{"one passing signature among failures", from, provPass, []DKIMResult{{Status: DKIMFail, Domain: "example.com"}, {Status: DKIMPass, Domain: "example.com"}}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := CombineSenderAuth(tt.from, tt.provider, tt.local)
			if v.Authenticated != tt.want {
				t.Fatalf("Authenticated = %v (%s), want %v", v.Authenticated, v.Reason, tt.want)
			}
			if v.Reason == "" {
				t.Error("verdict has no reason")
			}
			if v.Provider.DMARC != tt.provider.DMARC || len(v.Local) != len(tt.local) {
				t.Error("verdict dropped an input; part 2 must be able to record both")
			}
		})
	}
}
