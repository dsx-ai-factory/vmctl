// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package model implements the mlx5 command and event interfaces.
// The wire compatibility reference is upstream Linux v6.12.
package model

import (
	"encoding/binary"
	"errors"
	"math/bits"
	"slices"
	"time"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/usage"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

const (
	BARSize            = 1 << 20
	commandAddressHigh = 0x10
	commandAddressLow  = 0x14
	commandDoorbell    = 0x18
	commandSlots       = 32
	commandStride      = 64
	maxCommandSize     = 64 << 10
)

type Model struct {
	// Mailbox storage is owned by this frontend and reused between commands.
	// Input and output stay separate until dispatch and output DMA complete.
	commandInBlocks  []mailbox
	commandOutBlocks []mailbox
	preboot          prebootState
	// givenPages holds page addresses the driver gave with MANAGE_PAGES.
	givenPages        []uint64
	counters          ethernetCounters
	vportCounterBase  ethernetCounters
	statistics        *statistics.Collection
	stats             *statistics.Counters
	function          uint16
	parent            *Model
	sf                *subfunction
	sfSupported       bool
	sfs               [MaxSFs]subfunction
	vfLimit           uint16
	vfCount           uint16
	vfEnabled         [MaxVFs]bool
	vfs               [MaxVFs]*Model
	hostFunctions     *hostFunctions
	hostPrivilege     func() bool
	firmwareReady     func() bool
	sfInitObserver    func(int, SFInitSegment)
	embedded          bool
	remoteHostPort    bool
	pendingHostPolicy bool
	pendingPortChange bool
	portWasUp         bool
	port              portState
	switchID          uint64
	hwsLeaves         map[resourceKey]*hwsLeaf
	activeRQT         usage.Index[*hwsEntry, uint32]
	activeSTCUsage    usage.Index[stcUse, stcTarget]
	resourceLife      map[resourceKey]*resourceLifetime
	retiredSlots      map[resourceKey]bool
	flowCounters      map[uint32]*flowCounter
	meters            map[uint32]*meterObject
	tables            map[uint32]*flowTable
	modifyHeaders     map[uint32]*modifyHeader
	ingressRoots      map[uint16]uint32
	managerC0Pass     bool
	rootTable         uint32
	txRoot            uint32
	fdbRoot           uint32
	switchFlows       map[flowKey]*switchFlowQueue
	switchFlowOrder   []flowKey
	switchNextFlow    int
	switchDepth       int
	switchQueuePool   []*switchFlowQueue // bounded cache; empty queues hold no packet references
	switchBuffers     [][]byte           // frontend-owned, bounded reusable packet storage
	notifier          device.Notifier
	completionRetry   *time.Timer
	dispatching       bool
	ready             []packetWork
	packetDMA         *packetDMAScratch
	receiveVLAN       []byte
	hwsHashScratch    [44]byte     // owned by the model event thread
	readyBuffer       []packetWork // retains the allocation while ready advances
	queued            map[packetWork]bool
	blocked           map[packetWork]waitReason
	link              PacketLink
	mkeys             map[uint32][]byte
	mkeyPages         map[uint32][]uint64
	registeredKeys    map[uint32]*registeredKey
	cqs               map[uint32]*completionQueue
	objects           map[resourceKey]*nicObject
	nextNICIDs        map[uint16]uint32
	started           time.Time
	// ResourceTrace observes opt-in resource lifecycle diagnostics; nil disables it.
	ResourceTrace    func(format string, args ...any)
	ResourceTraceAll bool // Include successful commands at debug level.

	// CaptureAttachment identifies the owning native attachment in opt-in captures.
	CaptureAttachment string

	// Trace observes bounded command metadata; nil disables tracing.
	Trace               func(opcode, modifier uint16, input []byte, outputSize int, status byte)
	memory              device.Memory
	queue               uint64
	enabled             bool
	issi                uint16
	initialized         bool
	hostEndian          byte
	caps                [256]byte
	nodeDescription     [64]byte
	resources           map[resourceKey]bool
	resourceOwners      map[resourceKey]uint16
	qCounters           map[uint32]bool
	qCounterOutOfBuffer map[uint32]uint64
	eqs                 map[byte]*eventQueue
	pending             uint64
	pendingHigh         [3]uint64
	pendingSFs          uint64 // SF slots with newly queued interrupts
	userContexts        map[uint16]bool
	userMemory          map[uint32]*userMemory
}

func New(memory device.Memory) (*Model, error) {
	if memory == nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "mlx5 model requires guest DMA"}
	}
	m := &Model{memory: memory, started: time.Now()}
	m.resetResources()
	return m, nil
}

// SetFirmwareReady separates guest firmware availability from PCI attachment.
// The callback runs synchronously on the frontend, never waits for a peer, and
// may consume a newly arrived authority configuration before returning true.
func (m *Model) SetFirmwareReady(ready func() bool) { m.firmwareReady = ready }

func (m *Model) firmwareAvailable() bool {
	return m.firmwareReady == nil || m.firmwareReady()
}

// Read returns little-endian BAR values, as required by the native frontend.
// The register bytes themselves follow mlx5's big-endian initialization segment.
func (m *Model) Read(offset uint64, size uint32) uint64 {
	if size != 4 || offset%4 != 0 || offset >= BARSize {
		return 0
	}
	available := m.firmwareAvailable()
	var value uint32
	switch offset {
	case 0x1fc:
		if !available {
			value |= 1 << 31
		}
		if m.embedded {
			value |= 1 << 23 // ECPU in the initialization segment.
		}
	case 0x04:
		value = 5 << 16 // command interface revision, not a claimed firmware release
	case 0x1010:
		value = uint32((time.Since(m.started) / time.Second) & 0xffffffff)
	case commandAddressHigh:
		value = uint32(m.queue >> 32)
	case commandAddressLow:
		value = uint32(m.queue&0xffffffff) | 0x56 // log2(32 entries), log2(64-byte stride)
	}
	return uint64(bits.ReverseBytes32(value))
}

// Write processes a doorbell synchronously, with a bounded command/mailbox
// budget. A DMA failure is returned to the frontend callback owner for warning
// logging; it never becomes a successful completion. Malformed guest commands
// receive mlx5 delivery status, not a Go error.
func (m *Model) Write(offset, value uint64, size uint32) error {
	if (size != 4 && size != 8) || offset%uint64(size) != 0 || offset >= BARSize {
		return nil
	}
	if !m.firmwareAvailable() {
		return nil
	}
	if m.preboot.active {
		m.prebootDoorbell(offset, value, size)
		return nil
	}
	word := bits.ReverseBytes32(uint32(value & 0xffffffff))
	pageShift := uint(12 + get(m.caps[:], "cmd_hca_cap", "log_uar_page_sz"))
	if offset >= 8192 {
		doorbell := offset & ((1 << pageShift) - 1)
		uar := uint32((offset >> pageShift) & 0xffffffff)
		if m.resourceRetired(resourceKey{0x802, uar}) {
			return nil
		}
		if size == 4 && (doorbell == 0x40 || doorbell == 0x48) {
			m.armEQ(uar, word, doorbell == 0x40)
		}
		if size == 8 && doorbell == 0x20 {
			var db [8]byte
			binary.LittleEndian.PutUint64(db[:], value)
			return m.armCQ(uar, db)
		}
		if size == 4 && doorbell >= 0x800 && doorbell < 0x1000 && doorbell%0x100 == 4 {
			m.ringSQ(uar, word>>8)
		}
		// Each BlueFlame half begins with the WQE control segment.
		if size == 8 && doorbell >= 0x800 && doorbell < 0x1000 && doorbell%0x100 == 0 {
			var db [8]byte
			binary.LittleEndian.PutUint64(db[:], value)
			m.ringSQ(uar, binary.BigEndian.Uint32(db[4:])>>8)
		}
		return nil
	}
	if size != 4 {
		return nil
	}
	switch offset {
	case commandAddressHigh:
		m.queue = uint64(word)<<32 | m.queue&0xffffffff
		m.publishOwnSFInitSegment()
	case commandAddressLow:
		m.queue = m.queue&0xffffffff00000000 | uint64(word&0xfffff000)
		m.publishOwnSFInitSegment()
	case commandDoorbell:
		var result error
		for slot := range commandSlots {
			if word&(uint32(1)<<slot) != 0 {
				result = errors.Join(result, m.execute(m.queue+uint64(slot*commandStride)))
			}
		}
		return result
	}
	return nil
}

func (m *Model) Reset() {
	if m.completionRetry != nil {
		m.completionRetry.Stop()
		m.completionRetry = nil
	}
	for i := range m.sfs {
		if child := m.sfs[i].model; child != nil {
			child.Reset()
			child.stats.Queue(0)
		}
	}
	m.sfs = [MaxSFs]subfunction{}
	m.queue, m.issi, m.enabled, m.initialized = 0, 0, false, false
	m.publishOwnSFInitSegment()
	for index := range m.sfs {
		m.publishSFInitSegment(index)
	}
	m.vfEnabled = [MaxVFs]bool{}
	m.pendingPortChange = false
	if h := m.hostFunctions; h != nil {
		h.hello, h.dirty = true, true
		h.count, h.desired = 0, 0
		h.reported = 0
		h.barrier = false
		h.pending = nil
	}
	m.resetResources()
	m.hostFunctionsChanged()
}

func dmaFailure(operation string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "mlx5 command DMA failed",
		Fields: []diagnostic.Field{{Label: "operation", Value: operation}}, Cause: cause}
}

func (m *Model) execute(address uint64) error {
	var descriptor [commandStride]byte
	if err := m.memory.Read(address, descriptor[:]); err != nil {
		return dmaFailure("read command descriptor", err)
	}
	if descriptor[63]&1 == 0 {
		return nil // software owns this entry; duplicate doorbells are inert
	}
	// Completion subscriptions are those present when the command starts.
	// In particular CREATE_EQ is polled while no command EQ exists; posting
	// into the EQ it creates would replay an already-consumed command at arm.
	var completionEQs uint32
	for id, eq := range m.eqs {
		if eq.mask[0]&(1<<10) != 0 {
			completionEQs |= uint32(1) << (id - 1)
		}
	}
	status, err := m.command(&descriptor)
	if err != nil {
		// If the descriptor remains writable, release it with a firmware delivery
		// error. If it does not, retain HW ownership and let the driver time out.
		return errors.Join(err, m.complete(address, &descriptor, 6))
	}
	if err := m.complete(address, &descriptor, status); err != nil {
		return err
	}
	var data [32]byte
	binary.BigEndian.PutUint32(data[:4], uint32(1)<<uint((address-m.queue)/commandStride))
	for id := byte(1); id <= 32; id++ {
		if eq := m.eqs[id]; eq != nil && completionEQs&(uint32(1)<<(id-1)) != 0 {
			if err := m.emitEvent(eq, 0x0a, 0, data); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *Model) complete(address uint64, descriptor *[commandStride]byte, status byte) error {
	descriptor[63] = status << 1
	descriptor[61] = 0
	descriptor[61] = ^xor(descriptor[:])
	// Payload and signature precede ownership. Never release a command whose
	// output could not be written. Do not overwrite the driver's input fields.
	if err := m.memory.Write(address+32, descriptor[32:63]); err != nil {
		return dmaFailure("write command completion", err)
	}
	if err := m.memory.Write(address+63, descriptor[63:]); err != nil {
		return dmaFailure("release command ownership", err)
	}
	return nil
}

func (m *Model) command(d *[commandStride]byte) (byte, error) {
	if d[0] != 7 {
		return 0x10, nil // invalid command transport
	}
	if xor(d[:]) != 0xff {
		return 1, nil
	}
	inLength, outLength := binary.BigEndian.Uint32(d[4:8]), binary.BigEndian.Uint32(d[56:60])
	if inLength < 16 || inLength > maxCommandSize {
		return 7, nil
	}
	if outLength < 8 || outLength > maxCommandSize {
		return 8, nil
	}
	inBlocks, status, err := m.mailboxes(&m.commandInBlocks, binary.BigEndian.Uint64(d[8:16]), inLength-16, d[60], 5)
	if err != nil || status != 0 {
		return status, err
	}
	outBlocks, status, err := m.mailboxes(&m.commandOutBlocks, binary.BigEndian.Uint64(d[48:56]), max(outLength, 16)-16, d[60], 4)
	if err != nil || status != 0 {
		return status, err
	}
	input, output := make([]byte, int(inLength)), make([]byte, int(outLength))
	copy(input, d[16:32])
	for i, block := range inBlocks {
		copy(input[16+i*512:], block.data[:512])
	}
	if err := m.dispatch(input, output); err != nil {
		return 6, err
	}
	copy(d[32:48], output)
	for i := range outBlocks {
		block := &outBlocks[i]
		clear(block.data[:512])
		copy(block.data[:512], output[16+i*512:])
		block.data[574] = ^xor(block.data[512:574])
		block.data[575] = ^xor(block.data[:575])
		if err := m.memory.Write(block.address, block.data[:]); err != nil {
			return 6, dmaFailure("write output mailbox", err)
		}
	}
	return 0, nil
}

type mailbox struct {
	address uint64
	data    [576]byte
}

// Inspect both chains before dispatch, so malformed output cannot cause a
// state-changing firmware command to run. The message length bounds traversal;
// repeated/cyclic blocks and aliased descriptor memory are rejected separately.
func (m *Model) mailboxes(storage *[]mailbox, address uint64, length uint32, token, alignmentStatus byte) ([]mailbox, byte, error) {
	count := (int(length) + 511) / 512
	*storage = slices.Grow((*storage)[:0], count)[:count]
	blocks := *storage
	for i := range count {
		if address == 0 || address%1024 != 0 || address > ^uint64(0)-575 {
			return nil, alignmentStatus, nil
		}
		if address >= m.queue && address-m.queue < commandSlots*commandStride {
			return nil, 0x10, nil
		}
		// At most 128 blocks: avoid a per-command visited-address map.
		for j := 0; j < i; j++ {
			if blocks[j].address == address {
				return nil, 0x10, nil
			}
		}
		block := &blocks[i]
		block.address = address
		if err := m.memory.Read(address, block.data[:]); err != nil {
			return nil, 6, dmaFailure("read command mailbox", err)
		}
		if binary.BigEndian.Uint32(block.data[568:572]) != uint32(i) {
			return nil, 3, nil
		}
		if block.data[573] != token {
			return nil, 2, nil
		}
		address = binary.BigEndian.Uint64(block.data[560:568])
	}
	// Linux caches oversized input chains. Ignore unused tail blocks, as length
	// is authoritative; do not traverse, read or write the tail.
	return blocks, 0, nil
}

func xor(data []byte) byte {
	var result byte
	for _, b := range data {
		result ^= b
	}
	return result
}
