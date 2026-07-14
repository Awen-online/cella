package txbody

import (
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
)

// Verify reports whether this witness is a real signature over the given
// transaction body.
//
// The message signed is the 32 raw bytes of the body hash. It is not re-hashed,
// and it is not wrapped in anything. That is worth stating plainly, because
// Cella's other Ed25519 path does the opposite: the wallet sign-in and the
// signed positions in internal/server verify CIP-8, which wraps the payload in a
// COSE Sig_structure — ["Signature1", protected, aad, payload] — before signing.
// A ledger vkey witness does no such thing. Verifying a witness through the
// CIP-8 code would reject every genuine one, and the failure would look like a
// delegate's key being wrong rather than Cella's check being wrong.
func (w Witness) Verify(bodyHash string) error {
	pub, err := hex.DecodeString(w.PubKey)
	if err != nil {
		return fmt.Errorf("the public key is not hex: %w", err)
	}
	if len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("the public key is %d bytes; a vkey witness carries %d", len(pub), ed25519.PublicKeySize)
	}

	sig, err := hex.DecodeString(w.Signature)
	if err != nil {
		return fmt.Errorf("the signature is not hex: %w", err)
	}
	if len(sig) != ed25519.SignatureSize {
		return fmt.Errorf("the signature is %d bytes; a vkey witness carries %d", len(sig), ed25519.SignatureSize)
	}

	msg, err := hex.DecodeString(bodyHash)
	if err != nil {
		return fmt.Errorf("the body hash is not hex: %w", err)
	}
	if len(msg) != 32 {
		return fmt.Errorf("the body hash is %d bytes; a blake2b-256 is 32", len(msg))
	}

	if !ed25519.Verify(pub, msg, sig) {
		return fmt.Errorf("not a valid signature over this transaction's body (%s…). "+
			"It may have been made against a different transaction", bodyHash[:16])
	}
	return nil
}
