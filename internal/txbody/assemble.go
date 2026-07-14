package txbody

import (
	"bytes"
	"encoding/hex"
	"fmt"

	"github.com/fxamacker/cbor/v2"
)

// Assembling a transaction is the one place Cella writes CBOR rather than reads
// it, and it is the place where a mistake is worst: the body's bytes are what
// every delegate signed, so if assembly disturbs them by so much as a byte, the
// body hash changes, every witness becomes a signature over a transaction that
// no longer exists, and the node rejects the lot. The delegates would have
// signed correctly and still be told they were wrong.
//
// So the body is never re-encoded. It is sliced out of the original CBOR as
// opaque bytes and copied through verbatim, exactly as Decode does. Only the
// witness set is rebuilt, and only its vkey entry within that.
//
// The same care applies to the rest of the witness set. A committee's vote
// spends a Plutus script, so the set also carries the script itself (key 7) and
// its redeemers (key 5) — and the real mainnet transaction stores them in the
// order 0, 7, 5, which is not sorted. A canonical or deterministic encoder would
// reorder them, and fxamacker's canonical modes would in fact refuse these bytes
// outright, because they forbid the CBOR tags the ledger uses (258 for sets, 121
// for Plutus constructors). The map is therefore walked as ordered raw pairs and
// re-emitted in the order it arrived, with the default encoder. Nothing clever.

// setTag is the CBOR tag the Conway ledger puts in front of a set: 258.
var setTag = []byte{0xd9, 0x01, 0x02}

// witnessKey is the vkey-witness entry of the witness set.
const witnessKey = 0x00

// Assemble splices witnesses into a transaction's witness set and returns the
// result, leaving the transaction body byte-for-byte unchanged.
//
// Witnesses already carried by the transaction are kept — a committee's vote
// arrives having already been signed by the wallet that paid its fee, and
// dropping that signature would produce a transaction no node would accept.
// Duplicates are collapsed on the public key: the ledger encodes the witness set
// as a set, and a repeated entry makes the transaction undecodable.
func Assemble(raw []byte, add []Witness) ([]byte, error) {
	return rebuild(raw, add, false)
}

// Strip returns the transaction with its vkey witnesses removed: what a delegate
// is handed to sign.
//
// Everything else is carried through — the script, the redeemers, the body — so
// the delegate's own tooling shows them the whole transaction rather than a
// fragment of it. The body is untouched, so the hash they sign is the same hash
// the assembled transaction will carry.
func Strip(raw []byte) ([]byte, error) {
	return rebuild(raw, nil, true)
}

func rebuild(raw []byte, add []Witness, strip bool) ([]byte, error) {
	var parts []cbor.RawMessage
	if err := cbor.Unmarshal(raw, &parts); err != nil {
		return nil, fmt.Errorf("not a transaction: %w", err)
	}
	if len(parts) < 2 {
		return nil, fmt.Errorf("transaction has %d parts, want at least 2 (body, witness set)", len(parts))
	}
	body := parts[0] // never decoded, never re-encoded, never touched

	pairs, err := witnessPairs(parts[1])
	if err != nil {
		return nil, err
	}

	// The witnesses already on the transaction, in the order the ledger wrote
	// them, followed by the ones being added.
	var have []Witness
	for _, p := range pairs {
		if isWitnessKey(p.key) {
			if have, err = decodeWitnesses(wrapAsSet(p.val)); err != nil {
				return nil, fmt.Errorf("existing witnesses: %w", err)
			}
		}
	}
	var merged []Witness
	if !strip {
		merged = dedupe(append(append([]Witness{}, have...), add...))
	}

	// Rebuild the set, keeping every other entry — and the order — as found.
	var out []pair
	replaced := false
	for _, p := range pairs {
		if !isWitnessKey(p.key) {
			out = append(out, p)
			continue
		}
		replaced = true
		if len(merged) == 0 {
			continue // a set must not be empty: drop the key rather than emit []
		}
		val, err := encodeWitnesses(merged)
		if err != nil {
			return nil, err
		}
		out = append(out, pair{key: p.key, val: val})
	}
	if !replaced && len(merged) > 0 {
		val, err := encodeWitnesses(merged)
		if err != nil {
			return nil, err
		}
		out = append([]pair{{key: []byte{witnessKey}, val: val}}, out...)
	}

	witnessSet, err := encodeMap(out)
	if err != nil {
		return nil, err
	}

	// is_valid and auxiliary_data. An absent part must not be left empty: an
	// empty cbor.RawMessage marshals to null, which would put a null where the
	// ledger expects a bool.
	isValid := cbor.RawMessage{0xf5}
	if len(parts) > 2 && len(parts[2]) > 0 {
		isValid = parts[2]
	}
	aux := cbor.RawMessage{0xf6}
	if len(parts) > 3 && len(parts[3]) > 0 {
		aux = parts[3]
	}

	assembled, err := cbor.Marshal([]cbor.RawMessage{body, witnessSet, isValid, aux})
	if err != nil {
		return nil, fmt.Errorf("re-encoding the transaction: %w", err)
	}

	// Read back what we just wrote. The body hash must be the one every witness
	// signed, and every witness must have survived. This is cheap, and it makes
	// the one class of bug that matters impossible to ship: if assembly disturbed
	// the body, Cella refuses to hand the result to anybody.
	before, err := Decode(raw)
	if err != nil {
		return nil, fmt.Errorf("decoding the original: %w", err)
	}
	after, err := Decode(assembled)
	if err != nil {
		return nil, fmt.Errorf("the assembled transaction does not decode: %w", err)
	}
	if after.BodyHash != before.BodyHash {
		return nil, fmt.Errorf("assembly changed the transaction body: %s became %s. "+
			"Every witness signed the first; none of them signed the second",
			before.BodyHash, after.BodyHash)
	}
	if len(after.Witnesses) != len(merged) {
		return nil, fmt.Errorf("assembled %d witnesses but the result carries %d", len(merged), len(after.Witnesses))
	}
	return assembled, nil
}

// witnessPairs splits the witness set into its entries. An absent or null set is
// no entries rather than an error: an unwitnessed body is a legitimate thing to
// be handed.
func witnessPairs(raw cbor.RawMessage) ([]pair, error) {
	if len(raw) == 0 || (len(raw) == 1 && raw[0] == 0xf6) {
		return nil, nil
	}
	return mapPairs(raw)
}

func isWitnessKey(key cbor.RawMessage) bool {
	return len(key) == 1 && key[0] == witnessKey
}

// wrapAsSet puts a bare vkey array back inside a witness-set map so the existing
// decodeWitnesses can read it, rather than duplicating its parsing here.
func wrapAsSet(vkeys cbor.RawMessage) cbor.RawMessage {
	var b bytes.Buffer
	b.WriteByte(0xa1) // map(1)
	b.WriteByte(0x00) // key 0
	b.Write(vkeys)
	return b.Bytes()
}

// dedupe collapses repeated public keys, keeping the first occurrence — so the
// order the ledger wrote is preserved and additions land after it.
func dedupe(in []Witness) []Witness {
	seen := make(map[string]bool, len(in))
	out := make([]Witness, 0, len(in))
	for _, w := range in {
		if w.PubKey == "" || seen[w.PubKey] {
			continue
		}
		seen[w.PubKey] = true
		out = append(out, w)
	}
	return out
}

// encodeWitnesses writes the vkey witness set: tag 258, then an array of
// [public key, signature] pairs. This mirrors what the ledger emits, verified
// against a real mainnet transaction.
func encodeWitnesses(ws []Witness) (cbor.RawMessage, error) {
	var b bytes.Buffer
	b.Write(setTag)
	writeHead(&b, 4, uint64(len(ws))) // major type 4: array

	for _, w := range ws {
		pub, err := hex.DecodeString(w.PubKey)
		if err != nil || len(pub) != 32 {
			return nil, fmt.Errorf("witness public key must be 32 bytes of hex, got %q", w.PubKey)
		}
		sig, err := hex.DecodeString(w.Signature)
		if err != nil || len(sig) != 64 {
			return nil, fmt.Errorf("witness signature must be 64 bytes of hex, got %d chars", len(w.Signature))
		}
		writeHead(&b, 4, 2) // array(2)
		writeHead(&b, 2, 32)
		b.Write(pub)
		writeHead(&b, 2, 64)
		b.Write(sig)
	}
	return b.Bytes(), nil
}

// encodeMap writes a definite-length CBOR map from entries already encoded.
func encodeMap(pairs []pair) (cbor.RawMessage, error) {
	var b bytes.Buffer
	writeHead(&b, 5, uint64(len(pairs))) // major type 5: map
	for _, p := range pairs {
		b.Write(p.key)
		b.Write(p.val)
	}
	return b.Bytes(), nil
}

// writeHead writes a CBOR head: the major type and its argument.
func writeHead(b *bytes.Buffer, major byte, n uint64) {
	m := major << 5
	switch {
	case n < 24:
		b.WriteByte(m | byte(n))
	case n < 1<<8:
		b.WriteByte(m | 24)
		b.WriteByte(byte(n))
	case n < 1<<16:
		b.WriteByte(m | 25)
		b.WriteByte(byte(n >> 8))
		b.WriteByte(byte(n))
	default:
		b.WriteByte(m | 26)
		b.WriteByte(byte(n >> 24))
		b.WriteByte(byte(n >> 16))
		b.WriteByte(byte(n >> 8))
		b.WriteByte(byte(n))
	}
}
