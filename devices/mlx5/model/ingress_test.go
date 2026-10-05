// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func ingressRequest(port uint16, size int) []byte {
	in := make([]byte, size)
	in[8], in[16] = 0x80, 3
	binary.BigEndian.PutUint16(in[10:], port)
	return in
}
func ingressTable(t *testing.T, m *Model, port uint16, level byte) (uint32, uint32) {
	t.Helper()
	in := ingressRequest(port, 64)
	in[25], in[27] = level, 1
	table := mustCommand(t, m, 0x930, in)
	in = ingressRequest(port, 1024)
	binary.BigEndian.PutUint32(in[20:], table)
	binary.BigEndian.PutUint32(in[36:], 1)
	group := mustCommand(t, m, 0x933, in)
	return table, group
}
func ingressRoot(t *testing.T, m *Model, port uint16, table uint32) {
	t.Helper()
	in := ingressRequest(port, 64)
	binary.BigEndian.PutUint32(in[20:], table)
	mustCommand(t, m, 0x92f, in)
}
func ingressRule(port uint16, table, group uint32, action uint64, header uint32) []byte {
	in := ingressRequest(port, 832)
	binary.BigEndian.PutUint32(in[20:], table)
	ctx := in[64:]
	set(ctx, "flow_context", "group_id", uint64(group))
	set(ctx, "flow_context", "action", action)
	set(ctx, "flow_context", "modify_header_id", uint64(header))
	return in
}
func ingressHeader(t *testing.T, m *Model, metadata uint32) uint32 {
	t.Helper()
	in := metadataAlloc(16, 16, metadata)
	in[12] = 3
	return mustCommand(t, m, 0x940, in)
}
func ingressModifyPass(t *testing.T, m *Model, port uint16, mask byte, want byte) {
	t.Helper()
	in := sfRequest(port, 272)
	in[8], in[15], in[17] = 0x80, 0x10, mask
	if out := firmware(t, m, 0x753, in, 16); out[0] != want {
		t.Fatalf("port=%x pass=%x status=%x want=%x", port, mask, out[0], want)
	}
}

func TestIngressACLPerVportMetadata(t *testing.T) {
	_, m, _, _ := hostFunctionPair(t)
	m.enabled, m.initialized = true, true
	mustCommand(t, m, opAllocSF, sfRequest(SFBaseID, 16))
	ports := []uint16{m.managerVport(), 0xffff, 0, 1, SFBaseID}
	for i, port := range ports {
		table, group := ingressTable(t, m, port, 0)
		header := ingressHeader(t, m, uint32(i+1))
		mustCommand(t, m, 0x936, ingressRule(port, table, group, 0x41, header))
		ingressRoot(t, m, port, table)
	}
	for i, port := range ports {
		match, allow, lookupErr := m.ingressMatch(switchPacket{source: port, frame: ethernetFrame()})
		if lookupErr != nil {
			t.Fatal(lookupErr)
		}
		if !allow || binary.BigEndian.Uint32(match[236:]) != uint32(i+1)<<16 {
			t.Fatalf("port %x metadata=%x allow=%v", port, match[236:240], allow)
		}
	}
	// An unconfigured VF has no implicit tag; it cannot borrow its peer's ACL.
	match, allow, lookupErr := m.ingressMatch(switchPacket{source: 2, frame: ethernetFrame()})
	if lookupErr != nil {
		t.Fatal(lookupErr)
	}
	if !allow || binary.BigEndian.Uint32(match[236:]) != 0 {
		t.Fatal("unconfigured vport inherited another ACL")
	}
}

func TestIngressACLDefaultMissDropAndForwarding(t *testing.T) {
	m, _ := sfManager(t)
	uplink := &testLink{}
	m.link = uplink
	fdb, group := switchTestTable(t, m, 4)
	switchTestRule(t, m, fdb, group, 0, 0, 0, 0, 0xffff)
	table, aclGroup := ingressTable(t, m, 0, 0)
	ingressRoot(t, m, 0, table)
	frame := ethernetFrame()
	// OFED documents default ALLOW for unmatched ingress ACL traffic.
	if _, err := m.forwardSwitch(switchPacket{frame: frame}); err != nil {
		t.Fatal(err)
	}
	if len(uplink.tx) != 1 || !bytes.Equal(uplink.tx[0], frame) {
		t.Fatal("ACL default miss did not allow original frame")
	}
	mustCommand(t, m, 0x936, ingressRule(0, table, aclGroup, 2, 0))
	if _, err := m.forwardSwitch(switchPacket{frame: frame}); err != nil {
		t.Fatal(err)
	}
	if len(uplink.tx) != 1 {
		t.Fatal("explicit ingress DROP reached FDB forwarding")
	}
	in := ingressRule(0, table, aclGroup, 1, 0)
	in[7], in[27] = 1, 1
	mustCommand(t, m, 0x936, in)
	if _, err := m.forwardSwitch(switchPacket{frame: frame}); err != nil {
		t.Fatal(err)
	}
	if len(uplink.tx) != 2 {
		t.Fatal("replacement ALLOW did not resume forwarding")
	}
	in = ingressRequest(0, 64)
	in[7] = 1
	mustCommand(t, m, 0x92f, in)
	if m.ingressRoots[0] != 0 {
		t.Fatal("disconnect retained ingress root")
	}
}

func TestIngressACLIdentityAndReferences(t *testing.T) {
	m, _ := sfManager(t)
	a, ag := ingressTable(t, m, 0, 0)
	b, _ := ingressTable(t, m, 0xffff, 1)
	in := ingressRequest(0xffff, 64)
	binary.BigEndian.PutUint32(in[20:], a)
	for _, op := range []uint16{0x92f, 0x931, 0x934, 0x938, 0x93c} {
		if out := firmware(t, m, op, in, 16); out[0] != 3 {
			t.Fatalf("foreign vport op%x accepted: %x", op, out[0])
		}
	}
	// Cross-vport miss chains and table-jump destinations must fail atomically.
	in = ingressRequest(0, 64)
	binary.BigEndian.PutUint32(in[20:], a)
	in[15] = 1
	set(in[24:], "flow_table_context", "table_miss_action", 1)
	set(in[24:], "flow_table_context", "table_miss_id", uint64(b))
	if out := firmware(t, m, 0x93c, in, 16); out[0] != 3 {
		t.Fatalf("foreign miss table accepted: %x", out[0])
	}
	rule := append(ingressRule(0, a, ag, 4, 0), make([]byte, 8)...)
	set(rule[64:], "flow_context", "destination_list_size", 1)
	binary.BigEndian.PutUint32(rule[832:], b)
	rule[832] = 1
	if out := firmware(t, m, 0x936, rule, 16); out[0] != 3 {
		t.Fatalf("foreign jump accepted: %x", out[0])
	}
	foreignHeader := mustCommand(t, m, 0x940, metadataAlloc(16, 16, 1))
	if out := firmware(t, m, 0x936, ingressRule(0, a, ag, 0x41, foreignHeader), 16); out[0] != 3 {
		t.Fatalf("FDB header used by ingress: %x", out[0])
	}
	for _, port := range []uint16{0x7fff, SFBaseID} {
		if out := firmware(t, m, 0x930, ingressRequest(port, 64), 16); out[0] != 3 {
			t.Fatalf("missing vport %x accepted", port)
		}
	}
	m.switchID = 0
	if out := firmware(t, m, 0x930, ingressRequest(0, 64), 16); out[0] != 3 {
		t.Fatal("non-manager created ingress ACL")
	}
}

func TestIngressACLTableChainAndLifecycle(t *testing.T) {
	m, _ := sfManager(t)
	mustCommand(t, m, opAllocSF, sfRequest(SFBaseID, 16))
	port := uint16(SFBaseID)
	a, ag := ingressTable(t, m, port, 0)
	b, bg := ingressTable(t, m, port, 1)
	header := ingressHeader(t, m, 0x1234)
	mustCommand(t, m, 0x936, ingressRule(port, b, bg, 0x41, header))
	in := ingressRequest(port, 64)
	binary.BigEndian.PutUint32(in[20:], a)
	in[15] = 1
	set(in[24:], "flow_table_context", "table_miss_action", 1)
	set(in[24:], "flow_table_context", "table_miss_id", uint64(b))
	mustCommand(t, m, 0x93c, in)
	ingressRoot(t, m, port, a)
	match, allow, lookupErr := m.ingressMatch(switchPacket{source: port, frame: ethernetFrame()})
	if lookupErr != nil {
		t.Fatal(lookupErr)
	}
	if !allow || binary.BigEndian.Uint32(match[236:]) != 0x12340000 {
		t.Fatal("same-vport miss chain lost metadata")
	}
	// Replacing the miss with an explicit table jump uses the same walk.
	rule := append(ingressRule(port, a, ag, 4, 0), make([]byte, 8)...)
	set(rule[64:], "flow_context", "destination_list_size", 1)
	binary.BigEndian.PutUint32(rule[832:], b)
	rule[832] = 1
	mustCommand(t, m, 0x936, rule)
	match, allow, lookupErr = m.ingressMatch(switchPacket{source: port, frame: ethernetFrame()})
	if lookupErr != nil {
		t.Fatal(lookupErr)
	}
	if !allow || binary.BigEndian.Uint32(match[236:]) != 0x12340000 {
		t.Fatal("same-vport jump lost metadata")
	}
	if out := firmware(t, m, opDeallocSF, sfRequest(port, 16), 16); out[0] != 6 {
		t.Fatal("SF freed while its ingress tables were live")
	}
	m.Reset()
	if len(m.ingressRoots) != 0 || len(m.modifyHeaders) != 0 {
		t.Fatal("reset retained ingress resources")
	}
}

func TestESWVportRegisterPassValidation(t *testing.T) {
	m, _ := sfManager(t)
	mustCommand(t, m, opAllocSF, sfRequest(SFBaseID, 16))
	for _, port := range []uint16{0, 0xffff, SFBaseID} {
		in := sfRequest(port, 16)
		in[8] = 0x80
		out := firmware(t, m, 0x752, in, 272)
		if out[0] != 0 || !allZero(out[16:]) {
			t.Fatalf("initial ESW context port%x=%x", port, out[:18])
		}
	}
	ingressModifyPass(t, m, 0, 1, 0)
	in := make([]byte, 16)
	out := firmware(t, m, 0x752, in, 272)
	if out[0] != 0 || out[17] != 1 {
		t.Fatal("query did not return configured manager C0 pass")
	}
	// DevX whitelist queries may use a valid user context; mutations may not.
	uid := mustCommand(t, m, 0xa04, make([]byte, 64))
	binary.BigEndian.PutUint16(in[2:], uint16(uid))
	out = firmware(t, m, 0x752, in, 272)
	if out[0] != 0 || out[17] != 1 {
		t.Fatal("owned user query failed")
	}
	for _, port := range []uint16{0xffff, SFBaseID} {
		ingressModifyPass(t, m, port, 1, 3)
		ingressModifyPass(t, m, port, 0, 0)
	}
	ingressModifyPass(t, m, 0, 2, 3)
	if !m.managerC0Pass {
		t.Fatal("rejected request changed manager pass state")
	}
	for _, index := range []int{4, 6, 9, 12, 15} {
		in = make([]byte, 16)
		in[index] = 1
		if out := firmware(t, m, 0x752, in, 272); out[0] != 3 {
			t.Fatalf("query reserved byte %d accepted", index)
		}
	}
	for _, index := range []int{4, 6, 9, 12, 16, 18, 271} {
		in = make([]byte, 272)
		in[15] = 0x10
		in[index] |= 1
		if out := firmware(t, m, 0x753, in, 16); out[0] != 3 {
			t.Fatalf("modify reserved byte %d accepted", index)
		}
	}
	for _, tc := range []struct {
		op      uint16
		in, out int
		want    byte
	}{{0x752, 12, 272, 0x50}, {0x752, 16, 16, 0x51}, {0x753, 16, 16, 0x50}, {0x753, 272, 8, 0x51}} {
		if out := firmware(t, m, tc.op, make([]byte, tc.in), tc.out); out[0] != tc.want {
			t.Fatalf("length status=%x want=%x", out[0], tc.want)
		}
	}
	ingressModifyPass(t, m, 0, 0, 0)
	if m.managerC0Pass {
		t.Fatal("manager pass did not disable")
	}
}

func TestIngressACLMetadataManagerReceivePass(t *testing.T) {
	m, mem, _ := packetFixture(t)
	m.sfSupported, m.switchID = true, 1
	acl, ag := ingressTable(t, m, 0xffff, 0)
	header := ingressHeader(t, m, 0x1234)
	mustCommand(t, m, 0x936, ingressRule(0xffff, acl, ag, 0x41, header))
	ingressRoot(t, m, 0xffff, acl)
	fdb, fg := switchTestTable(t, m, 4)
	switchTestRule(t, m, fdb, fg, 0, 0xffff, 0, 0, 0)
	td := mustCommand(t, m, 0x816, make([]byte, 16))
	in := make([]byte, 272)
	set(in[32:], "tirc", "transport_domain", uint64(td))
	set(in[32:], "tirc", "inline_rqn", 1)
	tir := mustCommand(t, m, 0x900, in)
	in = make([]byte, 64)
	nic := mustCommand(t, m, 0x930, in)
	in = make([]byte, 1024)
	binary.BigEndian.PutUint32(in[20:], nic)
	in[63] = 8
	binary.BigEndian.PutUint32(in[64+236:], 0xffff0000)
	ng := mustCommand(t, m, 0x933, in)
	in = make([]byte, 840)
	binary.BigEndian.PutUint32(in[20:], nic)
	ctx := in[64:]
	set(ctx, "flow_context", "group_id", uint64(ng))
	set(ctx, "flow_context", "action", 4)
	set(ctx, "flow_context", "destination_list_size", 1)
	binary.BigEndian.PutUint32(section(ctx, "flow_context", "match_value")[236:], 0x12340000)
	binary.BigEndian.PutUint32(ctx[768:], tir)
	ctx[768] = 2
	mustCommand(t, m, 0x936, in)
	in = make([]byte, 64)
	binary.BigEndian.PutUint32(in[20:], nic)
	mustCommand(t, m, 0x92f, in)
	wqe := mem.data[0x51000:0x51010]
	binary.BigEndian.PutUint32(wqe, 2048)
	binary.BigEndian.PutUint32(wqe[4:], 0x144)
	binary.BigEndian.PutUint64(wqe[8:], 0x61000)
	binary.BigEndian.PutUint32(mem.data[0x30018:], 1)
	frame := ethernetFrame()
	packet := switchPacket{source: 0xffff, frame: frame}
	if _, err := m.forwardSwitch(packet); err != nil {
		t.Fatal(err)
	}
	if m.cqs[2].producer != 0 {
		t.Fatal("disabled C0 pass reached metadata-only NIC rule")
	}
	ingressModifyPass(t, m, 0, 1, 0)
	if _, err := m.forwardSwitch(packet); err != nil {
		t.Fatal(err)
	}
	if m.cqs[2].producer != 1 || !bytes.Equal(mem.data[0x61000:0x61000+len(frame)], frame) {
		t.Fatal("enabled C0 pass failed actual RQ DMA delivery")
	}
	ingressModifyPass(t, m, 0, 0, 0)
	if _, err := m.forwardSwitch(packet); err != nil {
		t.Fatal(err)
	}
	if m.cqs[2].producer != 1 {
		t.Fatal("disabled C0 pass still delivered")
	}
	// Frame traffic from an unconfigured source cannot inherit uplink metadata.
	ingressModifyPass(t, m, 0, 1, 0)
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
		t.Fatal(err)
	}
	if m.cqs[2].producer != 1 {
		t.Fatal("source-vport metadata leaked")
	}
}

func TestIngressACLMetadataFDBIsolation(t *testing.T) {
	m, _ := sfManager(t)
	uplink := &testLink{}
	m.link = uplink
	mustCommand(t, m, opAllocSF, sfRequest(SFBaseID, 16))
	for i, port := range []uint16{0, SFBaseID} {
		table, group := ingressTable(t, m, port, 0)
		header := ingressHeader(t, m, uint32(i+1))
		mustCommand(t, m, 0x936, ingressRule(port, table, group, 0x41, header))
		ingressRoot(t, m, port, table)
	}
	in := make([]byte, 64)
	in[16] = 4
	table := mustCommand(t, m, 0x930, in)
	in = make([]byte, 1024)
	in[16], in[63] = 4, 8
	binary.BigEndian.PutUint32(in[20:], table)
	binary.BigEndian.PutUint32(in[64+236:], 0xffff0000)
	group := mustCommand(t, m, 0x933, in)
	in = make([]byte, 840)
	in[16] = 4
	binary.BigEndian.PutUint32(in[20:], table)
	ctx := in[64:]
	set(ctx, "flow_context", "group_id", uint64(group))
	set(ctx, "flow_context", "action", 4)
	set(ctx, "flow_context", "destination_list_size", 1)
	binary.BigEndian.PutUint32(section(ctx, "flow_context", "match_value")[236:], 0x10000)
	binary.BigEndian.PutUint32(ctx[768:], 0xffff)
	mustCommand(t, m, 0x936, in)
	in = make([]byte, 64)
	in[16] = 4
	binary.BigEndian.PutUint32(in[20:], table)
	mustCommand(t, m, 0x92f, in)
	frame := ethernetFrame()
	for _, port := range []uint16{0, SFBaseID, 0xffff} {
		if _, err := m.forwardSwitch(switchPacket{source: port, frame: frame}); err != nil {
			t.Fatal(err)
		}
	}
	if len(uplink.tx) != 1 || !bytes.Equal(uplink.tx[0], frame) {
		t.Fatal("C0 FDB match did not isolate source-vport traffic")
	}
}

func TestIngressACLCapabilitiesAndRootCleanup(t *testing.T) {
	m, _ := sfManager(t)
	in := make([]byte, 16)
	in[7] = 18 // e_switch_cap group9, maximum
	esw := firmware(t, m, 0x100, in, 4112)
	if esw[0] != 0 || esw[17]&0x80 == 0 {
		t.Fatal("uplink ingress ACL support missing")
	}
	in[7] = 16
	caps := firmware(t, m, 0x100, in, 4112)
	if caps[0] != 0 || caps[16] != 1 {
		t.Fatal("C0 pass capability missing or over-advertised")
	}
	acl := caps[16+128 : 16+192]
	for name, want := range map[string]uint64{"ft_support": 1, "max_ft_level": 64, "log_max_modify_header_context": 7, "max_modify_header_actions": 8, "sw_owner": 0, "sw_owner_v2": 0, "execute_aso": 0, "flow_counter": 0, "push_vlan": 0} {
		if got := get(acl, "flow_table_prop_layout", name); got != want {
			t.Fatalf("cap %s=%d want%d", name, got, want)
		}
	}
	if !allZero(caps[16+192 : 16+256]) {
		t.Fatal("unsupported egress ACL advertised")
	}
	for _, name := range []string{"ft_field_support", "ft_field_bitmask_support"} {
		if get(section(acl, "flow_table_prop_layout", name), "flow_table_fields_supported", "metadata_reg_c_0") != 1 {
			t.Fatal("ACL C0 match support missing")
		}
	}
	in[7] = 14
	nic := firmware(t, m, 0x100, in, 4112)
	properties := section(nic[16:], "flow_table_nic_cap", "flow_table_properties_nic_receive")
	if get(section(properties, "flow_table_prop_layout", "ft_field_support"), "flow_table_fields_supported", "metadata_reg_c_0") != 1 {
		t.Fatal("manager NIC C0 matching not advertised")
	}
	// Empty root destruction disconnects its vport only; another root survives.
	in = ingressRequest(0, 64)
	a := mustCommand(t, m, 0x930, in)
	in = ingressRequest(0xffff, 64)
	b := mustCommand(t, m, 0x930, in)
	ingressRoot(t, m, 0, a)
	ingressRoot(t, m, 0xffff, b)
	in = ingressRequest(0, 64)
	binary.BigEndian.PutUint32(in[20:], a)
	mustCommand(t, m, 0x931, in)
	if m.ingressRoots[0] != 0 || m.ingressRoots[0xffff] != b {
		t.Fatal("root destruction changed another vport")
	}
	m.managerC0Pass = true
	m.Reset()
	if m.managerC0Pass {
		t.Fatal("reset preserved manager pass configuration")
	}
}

func TestIngressACLRejectsUnsupportedWireFields(t *testing.T) {
	for _, tc := range []struct {
		name  string
		index int
		value byte
	}{
		{"other eswitch", 8, 0xc0}, {"remote owner", 18, 1}, {"RTC owner", 26, 0x80},
		{"ICM root", 48, 1}, {"domain miss", 24, 2}, {"reserved byte", 12, 1}, {"excess level", 25, 64},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := sfManager(t)
			in := ingressRequest(0, 64)
			in[tc.index] = tc.value
			if out := firmware(t, m, 0x930, in, 16); out[0] != 3 {
				t.Fatalf("unsupported input accepted: %x", out[0])
			}
			if len(m.tables) != 0 {
				t.Fatal("failed creation mutated tables")
			}
		})
	}
	m, _ := sfManager(t)
	a, ag := ingressTable(t, m, 0, 0)
	// A table cannot reference itself, a lower level, or an alternate vport root.
	in := ingressRequest(0, 64)
	binary.BigEndian.PutUint32(in[20:], a)
	in[17] = 1
	if out := firmware(t, m, 0x92f, in, 16); out[0] != 3 {
		t.Fatal("alternate root-vport field accepted")
	}
	in = ingressRequest(0, 64)
	binary.BigEndian.PutUint32(in[20:], a)
	in[15] = 1
	set(in[24:], "flow_table_context", "table_miss_action", 1)
	set(in[24:], "flow_table_context", "table_miss_id", uint64(a))
	if out := firmware(t, m, 0x93c, in, 16); out[0] != 3 {
		t.Fatal("cyclic miss chain accepted")
	}
	in[15] = 0x80
	if out := firmware(t, m, 0x93c, in, 16); out[0] != 3 {
		t.Fatal("unsupported modify selector accepted")
	}
	mustCommand(t, m, 0x936, ingressRule(0, a, ag, 1, 0))
	in = ingressRule(0, a, ag, 2, 0)
	in[7] = 1
	if out := firmware(t, m, 0x936, in, 16); out[0] != 3 {
		t.Fatal("unselected action replacement accepted")
	}
	in[27] = 1
	mustCommand(t, m, 0x936, in)
	in = ingressRequest(0xffff, 1024)
	binary.BigEndian.PutUint32(in[20:], a)
	if out := firmware(t, m, 0x933, in, 16); out[0] != 3 {
		t.Fatal("cross-vport group creation accepted")
	}
	in = ingressRule(0xffff, a, ag, 1, 0)
	if out := firmware(t, m, 0x936, in, 16); out[0] != 3 {
		t.Fatal("cross-vport rule creation accepted")
	}
}

func TestESWVportEmbeddedManagerIdentity(t *testing.T) {
	_, m, _, _ := hostFunctionPair(t)
	m.enabled, m.initialized = true, true
	// Self names ECPF manager 0xfffe; other-vport zero names the host PF.
	in := make([]byte, 272)
	in[15], in[17] = 0x10, 1
	mustCommand(t, m, 0x753, in)
	q := sfRequest(m.managerVport(), 16)
	q[8] = 0x80
	out := firmware(t, m, 0x752, q, 272)
	if out[0] != 0 || out[17] != 1 {
		t.Fatal("self did not resolve embedded manager")
	}
	q = sfRequest(0, 16)
	q[8] = 0x80
	out = firmware(t, m, 0x752, q, 272)
	if out[0] != 0 || out[17] != 0 {
		t.Fatal("host PF inherited embedded-manager pass")
	}
	ingressModifyPass(t, m, 0, 1, 3)
	for _, op := range []uint16{0x752, 0x753} {
		n, outlen := 16, 272
		if op == 0x753 {
			n, outlen = 272, 16
		}
		in = sfRequest(0x7fff, n)
		in[8] = 0x80
		if op == 0x753 {
			in[15] = 0x10
		}
		if out := firmware(t, m, op, in, outlen); out[0] != 3 {
			t.Fatalf("unknown vport opcode%x accepted", op)
		}
	}
	uid := mustCommand(t, m, 0xa04, make([]byte, 64))
	in = make([]byte, 272)
	binary.BigEndian.PutUint16(in[2:], uint16(uid))
	in[15] = 0x10
	if out := firmware(t, m, 0x753, in, 16); out[0] != 2 {
		t.Fatal("userspace mutated pass configuration")
	}
	in = make([]byte, 16)
	binary.BigEndian.PutUint16(in[2:], 0x7ffe)
	if out := firmware(t, m, 0x752, in, 272); out[0] != 3 {
		t.Fatal("unknown userspace context queried ESW")
	}
}
