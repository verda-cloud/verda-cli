// Copyright 2026 Verda Cloud Oy
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package vm

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha512"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"slices"
)

const (
	snpIDBlockSize = 96
	snpIDAuthSize  = 4096
	// knownSNPPolicy is the guest policy Provision sets today; the API is the authority, so a mismatch only warns.
	knownSNPPolicy = 0x30000
)

// validateSNPIdentity uses the ID_BLOCK and ID_AUTH layouts in AMD publication 56860, SNP_LAUNCH_FINISH.
func (s *launchSecurity) validateSNPIdentity() ([]string, error) {
	block, auth := s.IDBlock, s.IDAuth
	if len(block) != snpIDBlockSize || len(auth) != snpIDAuthSize {
		return nil, fmt.Errorf("--id-block-file must contain %d bytes and --id-auth-file must contain %d bytes", snpIDBlockSize, snpIDAuthSize)
	}
	var warnings []string
	if policy := binary.LittleEndian.Uint64(block[0x58:]); policy != knownSNPPolicy {
		warnings = append(warnings, fmt.Sprintf("--id-block-file specifies guest policy %#x; Verda currently launches SEV-SNP guests with policy %#x, so the firmware will refuse the launch unless the backend policy changed", policy, knownSNPPolicy))
	}
	if s.expectedLaunchDigest != nil {
		expected, err := hex.DecodeString(*s.expectedLaunchDigest)
		if err != nil || len(expected) != sha512.Size384 {
			return nil, errors.New("--expected-launch-digest must contain exactly 96 hexadecimal digits")
		}
		if !bytes.Equal(block[:sha512.Size384], expected) {
			return nil, errors.New("the launch digest in --id-block-file differs from --expected-launch-digest. Check that the ID block was signed for the intended guest configuration")
		}
	}
	idKey := auth[0x240:0x644]
	if !verifySNPSignature(binary.LittleEndian.Uint32(auth[:4]), idKey, auth[0x40:0x240], block) {
		return nil, errors.New("the ID block signature is invalid. Supply the --id-auth-file generated for this --id-block-file")
	}
	if s.AuthorKeyEnabled && !verifySNPSignature(binary.LittleEndian.Uint32(auth[4:8]), auth[0x880:0xc84], auth[0x680:0x880], idKey) {
		return nil, errors.New("the author signature on the ID key is invalid. Regenerate --id-auth-file with the author key that signs the ID key")
	}
	return warnings, nil
}

// verifySNPSignature reads AMD's zero-extended, 72-byte little-endian integers (publication 56860, Digital Signatures).
func verifySNPSignature(algorithm uint32, key, signature, message []byte) bool {
	const (
		ecdsaSHA384 = 1
		curveP384   = 2
		fieldSize   = 72
		coordSize   = 48
	)
	if algorithm != ecdsaSHA384 || binary.LittleEndian.Uint32(key[:4]) != curveP384 {
		return false
	}
	var point [1 + 2*coordSize]byte
	point[0] = 4 // SEC 1 uncompressed point
	for i := range 2 {
		offset := 4 + i*fieldSize
		coord := snpInteger(key[offset : offset+fieldSize])
		if coord.BitLen() > coordSize*8 {
			return false
		}
		coord.FillBytes(point[1+i*coordSize : 1+(i+1)*coordSize])
	}
	publicKey, err := ecdsa.ParseUncompressedPublicKey(elliptic.P384(), point[:])
	if err != nil {
		return false
	}
	digest := sha512.Sum384(message)
	return ecdsa.Verify(publicKey, digest[:], snpInteger(signature[:fieldSize]), snpInteger(signature[fieldSize:2*fieldSize]))
}

func snpInteger(field []byte) *big.Int {
	b := bytes.Clone(field)
	slices.Reverse(b)
	return new(big.Int).SetBytes(b)
}
