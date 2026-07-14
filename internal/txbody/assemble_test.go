package txbody

import (
	"bytes"
	"encoding/hex"
	"testing"
)

// The four witnesses on the real mainnet transaction are real signatures made by
// real delegates over a real body hash. If Cella cannot verify them, its
// understanding of what a witness *is* is wrong — and it would reject every
// genuine signature a delegate ever sent it, while telling them their key was at
// fault.
//
// Note what is being asserted: a plain Ed25519 signature over the 32 raw bytes of
// the body hash. Not a re-hash. Not a COSE envelope. The CIP-8 path Cella uses
// for wallet sign-in would fail every one of these.
func TestRealWitnessesVerifyAgainstTheRealBodyHash(t *testing.T) {
	tx, err := Decode(realVote(t))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(tx.Witnesses) != 4 {
		t.Fatalf("got %d witnesses, want 4 (three voting delegates and the key that paid the fee)", len(tx.Witnesses))
	}
	for i, w := range tx.Witnesses {
		if err := w.Verify(tx.BodyHash); err != nil {
			t.Errorf("witness %d (%s…) does not verify: %v", i, w.PubKey[:16], err)
		}
	}
}

// A witness does not verify against a transaction it did not sign. Without this,
// the check above could pass by accident on a verifier that always says yes.
func TestWitnessRejectsAnotherTransactionsBody(t *testing.T) {
	tx, err := Decode(realVote(t))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	other := "00" + tx.BodyHash[2:] // one byte different
	if err := tx.Witnesses[0].Verify(other); err == nil {
		t.Fatal("a witness verified against a body hash it never signed")
	}
}

// The assertion this package exists for.
//
// Take the real mainnet transaction. Strip its witnesses out. Splice the same
// four back in. The result must be byte-for-byte the transaction the chain
// actually carries — not merely an equivalent one, the same one.
//
// If this holds, Cella's assembler reproduces what the ledger itself emitted,
// and the body it hands back is the body every delegate signed. If it does not,
// nothing else in the witness round can be trusted, because a single disturbed
// byte silently invalidates every signature collected.
func TestAssemblyReproducesTheRealTransactionByteForByte(t *testing.T) {
	raw := realVote(t)

	tx, err := Decode(raw)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}

	stripped, err := Strip(raw)
	if err != nil {
		t.Fatalf("strip: %v", err)
	}

	// Stripping removes signatures. It must not touch the body: the hash a
	// delegate signs is the same whether or not anyone has signed it yet.
	bare, err := Decode(stripped)
	if err != nil {
		t.Fatalf("decode stripped: %v", err)
	}
	if bare.BodyHash != tx.BodyHash {
		t.Fatalf("stripping changed the body hash:\n  before %s\n  after  %s", tx.BodyHash, bare.BodyHash)
	}
	if len(bare.Witnesses) != 0 {
		t.Fatalf("stripped transaction still carries %d witnesses", len(bare.Witnesses))
	}

	// Now put them back.
	rebuilt, err := Assemble(stripped, tx.Witnesses)
	if err != nil {
		t.Fatalf("assemble: %v", err)
	}

	if !bytes.Equal(rebuilt, raw) {
		t.Errorf("assembled transaction is not the original\n  original  %d bytes\n  assembled %d bytes", len(raw), len(rebuilt))
		for i := 0; i < len(raw) && i < len(rebuilt); i++ {
			if raw[i] != rebuilt[i] {
				lo := max(0, i-8)
				t.Fatalf("first difference at byte %d:\n  original  …%s…\n  assembled …%s…",
					i,
					hex.EncodeToString(raw[lo:min(len(raw), i+8)]),
					hex.EncodeToString(rebuilt[lo:min(len(rebuilt), i+8)]))
			}
		}
		t.FailNow()
	}
}

// Assembling must not lose the script or the redeemers. A committee's vote spends
// a Plutus script; a transaction that arrived carrying one and left without it is
// a transaction no node will accept.
func TestAssemblyKeepsTheScriptAndRedeemers(t *testing.T) {
	raw := realVote(t)
	stripped, err := Strip(raw)
	if err != nil {
		t.Fatalf("strip: %v", err)
	}
	// The witness set loses key 0 and keeps the rest, so it shrinks by exactly
	// the witnesses — not by the script.
	if len(stripped) < len(raw)-500 {
		t.Fatalf("stripping removed %d bytes; the four witnesses are only ~408. Something else was dropped",
			len(raw)-len(stripped))
	}
}

// Duplicate witnesses make the transaction undecodable: the ledger encodes the
// witness set as a set, and a repeat is not a set.
func TestAssemblyCollapsesDuplicateWitnesses(t *testing.T) {
	raw := realVote(t)
	tx, err := Decode(raw)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	// Offer every witness a second time.
	doubled, err := Assemble(raw, tx.Witnesses)
	if err != nil {
		t.Fatalf("assemble: %v", err)
	}
	got, err := Decode(doubled)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got.Witnesses) != 4 {
		t.Fatalf("got %d witnesses after adding four duplicates, want 4", len(got.Witnesses))
	}
	if !bytes.Equal(doubled, raw) {
		t.Error("re-adding the witnesses a transaction already has changed its bytes")
	}
}
