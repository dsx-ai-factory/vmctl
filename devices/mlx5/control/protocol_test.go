// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/hex"
	"testing"
)

func TestControlWireLayout(t *testing.T) {
	r := Request{Operation: SetMode, ID: 0x8877665544332211, Generation: 3, Mode: ZeroTrust}
	b := r.Encode()
	if got := hex.EncodeToString(b[:]); got != "0100020000000000112233445566778803000000000000000200000000000000" {
		t.Fatal(got)
	}
	decoded, valid := DecodeRequest(b[:])
	if !valid || decoded != r {
		t.Fatalf("decode: %+v %v", decoded, valid)
	}
	for _, offset := range []int{0, 4, 5, 6, 7, 28, 29, 30, 31} {
		bad := b
		bad[offset] = 0xff
		if _, valid := DecodeRequest(bad[:]); valid {
			t.Fatalf("accepted invalid/reserved byte %d", offset)
		}
	}
	for _, request := range []Request{
		{Operation: QueryMode}, {Operation: QueryMode, ID: 1, Mode: ZeroTrust},
		{Operation: SetMode, ID: 1, Mode: ZeroTrust}, {Operation: SetMode, ID: 1, Mode: 99, Generation: 1},
		{Operation: SetMode, ID: 1, Mode: ZeroTrust, Generation: 1<<63 - 1}, {Operation: 99, ID: 1},
	} {
		bad := request.Encode()
		if _, valid := DecodeRequest(bad[:]); valid {
			t.Fatalf("accepted %+v", request)
		}
	}
	response := Response{Operation: SetMode, ID: r.ID, Status: Denied, Snapshot: Snapshot{Mode: ZeroTrust, Generation: 4}}
	encoded := response.Encode()
	got, valid := DecodeResponse(encoded[:])
	if !valid || got != response {
		t.Fatalf("response: %+v, %v", got, valid)
	}
}
