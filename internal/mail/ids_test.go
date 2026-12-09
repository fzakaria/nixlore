package mail

import "testing"

// TestParseID checks that every Message-ID the list mints reads back as
// the GitHub object it stands for, and that a foreign Message-ID does not.
// The sendmail command depends on this to turn a reply into a comment on
// the right thread. The test parses one ID of each form.
func TestParseID(t *testing.T) {
	cases := []struct {
		id   string
		want Ref
	}{
		{"<4242@nixpkgs.nixlore.dev>", Ref{Number: 4242, Kind: RefThread}},
		{"<4242.patch.111111111111@nixpkgs.nixlore.dev>", Ref{Number: 4242, Kind: RefPatch, OID: "111111111111"}},
		{"<4242.c900@nixpkgs.nixlore.dev>", Ref{Number: 4242, Kind: RefComment, ID: 900}},
		{"<4242.r700@nixpkgs.nixlore.dev>", Ref{Number: 4242, Kind: RefReview, ID: 700}},
		{"<4242.rc800@nixpkgs.nixlore.dev>", Ref{Number: 4242, Kind: RefReviewComment, ID: 800}},
		{"<4242.merged.1796810400@nixpkgs.nixlore.dev>", Ref{Number: 4242, Kind: RefEvent}},
	}
	for _, c := range cases {
		got, ok := testList.ParseID(c.id)
		if !ok {
			t.Errorf("%s did not parse", c.id)
			continue
		}
		if got != c.want {
			t.Errorf("%s parsed as %+v, want %+v", c.id, got, c.want)
		}
	}

	// IDs of another list, of another host, and of no known form.
	foreign := []string{
		"<4242@nix.nixlore.dev>",
		"<20261209100000.12345-1-alice@example.org>",
		"<4242.x9@nixpkgs.nixlore.dev>",
		"<abc@nixpkgs.nixlore.dev>",
		"",
	}
	for _, id := range foreign {
		if got, ok := testList.ParseID(id); ok {
			t.Errorf("%q parsed as %+v", id, got)
		}
	}
}
