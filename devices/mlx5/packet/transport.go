// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package packet transports Ethernet frames between native client functions and
// the DPU server. Authentication comes from peer membership, never frame bytes.
package packet

import (
	"bytes"
	"encoding/binary"
	"slices"
	"strconv"
	"sync"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
	"github.com/nvidia-dev/vmctl/devices/mlx5/management"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

const MaxFrame = limits.MaxFrame

// Reject builds against an older SDK that cannot carry one complete jumbo frame.
var _ [device.MaxMessageSize - 16 - MaxFrame]byte

var magic = []byte{'M', 'L', 'X', '5', 'P', 'K', 'T', 1}

type Router struct {
	channels     [5]channel
	mu           sync.Mutex
	peers        device.Peers
	queues       [5][]device.Message
	queueBuffers [5][]device.Message
	stats        [5]*statistics.Counters
	changed      chan struct{}
	notifier     device.Notifier
	// Retain overflow only for reliable control channels. Packet overflow
	// must be dropped so a stalled receiver cannot block shared transport.
	pending      device.Message
	hasPending   bool
	pendingIndex int
}
type channel struct {
	router *Router
	index  int
}

func NewRouter(peers device.Peers) *Router {
	r := &Router{peers: peers, changed: make(chan struct{}, 1)}
	for i := range r.channels {
		r.channels[i] = channel{r, i}
	}
	return r
}

// SetStatistics assigns optional counters before workers are attached.
func (r *Router) SetStatistics(c *statistics.Collection) {
	for i, name := range []string{"control", "packets", "management", "configuration", "host-functions"} {
		r.stats[i] = c.Group("router/" + name)
		r.stats[i].Capacity(limits.SoftwareQueueDepth)
	}
}

// SetNotifier binds the frontend wake capability before workers are attached.
func (r *Router) SetNotifier(n device.Notifier) { r.notifier = n }
func (r *Router) Changes() <-chan struct{}      { return r.changed }
func (r *Router) Subscribe() (device.PeerSubscription, error) {
	peers, ok := r.peers.(device.ObservablePeers)
	if !ok {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "Device packet transport requires peer notifications"}
	}
	return peers.Subscribe(), nil
}
func (r *Router) Notify() {
	select {
	case r.changed <- struct{}{}:
	default:
	}
	if r.notifier != nil {
		r.notifier.Notify()
	}
}
func (c channel) Notify()                     { c.router.Notify() }
func (r *Router) Control() device.Peers       { return &r.channels[0] }
func (r *Router) Packets() device.Peers       { return &r.channels[1] }
func (r *Router) Management() device.Peers    { return &r.channels[2] }
func (r *Router) Configuration() device.Peers { return &r.channels[3] }
func (r *Router) HostFunctions() device.Peers { return &r.channels[4] }
func (r *Router) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stats[1].Add(statistics.ResetDrops, uint64(len(r.queues[1])))
	for _, queue := range r.queues {
		for _, msg := range queue {
			device.ReleasePacketConsume(msg.Data)
		}
	}
	if r.hasPending {
		device.ReleasePacketConsume(r.pending.Data)
	}
	r.queues = [5][]device.Message{}
	r.queueBuffers = [5][]device.Message{}
	r.pending = device.Message{}
	r.hasPending = false
	for _, stats := range r.stats {
		stats.Queue(0)
		stats.Blocked(false)
		stats.Add(statistics.Resets, 1)
	}
}
func (c channel) List() []device.PeerInfo { return c.router.peers.List() }
func (c channel) AppendPeers(dst []device.PeerInfo) []device.PeerInfo {
	return device.AppendPeers(c.router.peers, dst)
}

// Subscribe satisfies device.ObservablePeers so callers that only need to
// know when peer state might have changed - not the full membership on every
// check - can wait for a signal instead of polling List() every cycle. A
// channel whose underlying peers is not observable falls back to a
// subscription that never fires; callers must treat that as "always recheck",
// not "nothing ever changes".
func (c channel) Subscribe() device.PeerSubscription {
	sub, err := c.router.Subscribe()
	if err != nil {
		return nil
	}
	return sub
}
func (c channel) TrySend(to device.PeerID, data []byte) device.SendResult {
	return c.router.peers.TrySend(to, data)
}

// enqueue is called with mu held. Preserve consumed queue capacity so the
// demultiplexer can route steady traffic without allocating message storage.
func (r *Router) enqueue(index int, message device.Message) {
	queue := r.queues[index]
	if len(queue) == cap(queue) {
		if len(queue)+1 <= cap(r.queueBuffers[index])/2 {
			ready := r.queueBuffers[index][:len(queue)]
			copy(ready, queue)
			// The exhausted tail cannot overlap this prefix: the allocation has
			// room for at least twice the live count plus the incoming message.
			clear(queue)
			queue = ready
		} else {
			queue = slices.Grow(queue, len(queue)+2)
			r.queueBuffers[index] = queue[:0]
		}
	}
	r.queues[index] = append(queue, message)
}

func (c channel) TryReceive() (device.Message, bool) {
	r := c.router
	r.mu.Lock()
	defer r.mu.Unlock()
	for range 64 {
		if len(r.queues[c.index]) > 0 {
			message := r.queues[c.index][0]
			r.queues[c.index][0] = device.Message{}
			r.queues[c.index] = r.queues[c.index][1:]
			r.stats[c.index].Add(statistics.QueueDelivered, 1)
			r.stats[c.index].Queue(uint64(len(r.queues[c.index])))
			return message, true
		}
		if r.hasPending {
			if len(r.queues[r.pendingIndex]) >= limits.SoftwareQueueDepth {
				return device.Message{}, false
			}
			r.enqueue(r.pendingIndex, r.pending)
			r.stats[r.pendingIndex].Add(statistics.QueueAccepted, 1)
			r.stats[r.pendingIndex].Blocked(false)
			r.stats[r.pendingIndex].Queue(uint64(len(r.queues[r.pendingIndex])))
			if r.pendingIndex != c.index {
				r.Notify()
			}
			r.pending = device.Message{}
			r.hasPending = false
			continue
		}
		message, ok := r.peers.TryReceive()
		if !ok {
			return device.Message{}, false
		}
		index := 0
		if len(message.Data) >= 8 && bytes.Equal(message.Data[:8], magic) {
			index = 1
		} else if len(message.Data) >= 8 && string(message.Data[:8]) == "MLX5CFG4" {
			index = 3
		} else if len(message.Data) >= 8 && string(message.Data[:8]) == "MLX5HST1" {
			index = 4
		} else if management.IsMessage(message.Data) {
			index = 2
		}
		if len(r.queues[index]) < limits.SoftwareQueueDepth {
			r.enqueue(index, message)
			r.stats[index].Add(statistics.QueueAccepted, 1)
			r.stats[index].Queue(uint64(len(r.queues[index])))
			if index != c.index {
				r.Notify()
			}
		} else if index == 1 {
			// Ethernet ingress is lossy: preserve control-plane progress when
			// the packet consumer is stalled, including a link-down VF.
			r.stats[index].Add(statistics.QueueFullDrops, 1)
			device.ReleasePacketConsume(message.Data)
		} else {
			// The message is already off the wire and cannot be put back.
			// Hold it instead of dropping it; demultiplexing stops until
			// the target channel's queue drains.
			r.pending, r.pendingIndex, r.hasPending = message, index, true
			r.stats[index].Blocked(true)
			return device.Message{}, false
		}
	}
	r.Notify() // The bounded demultiplexer may still have unread input.
	return device.Message{}, false
}

func encode(function uint16, frame []byte) []byte {
	return encodeInto(nil, function, frame)
}

// encodeInto reuses caller-owned scratch. Peers.TrySend copies the payload
// before returning, so the scratch can be reused immediately after that call.
func encodeInto(wire []byte, function uint16, frame []byte) []byte {
	if len(frame) < 14 || len(frame) > MaxFrame || function > 63 {
		return nil
	}
	size := 16 + len(frame)
	if cap(wire) < size {
		wire = make([]byte, size)
	} else {
		wire = wire[:size]
	}
	clear(wire[12:16])
	copy(wire, magic)
	binary.LittleEndian.PutUint16(wire[8:10], function)
	binary.LittleEndian.PutUint16(wire[10:12], uint16(len(frame)&0xffff))
	copy(wire[16:], frame)
	return wire
}
func decode(wire []byte) (uint16, []byte, bool) {
	if len(wire) < 30 || len(wire) > 16+MaxFrame || !bytes.Equal(wire[:8], magic) || binary.LittleEndian.Uint32(wire[12:16]) != 0 {
		return 0, nil, false
	}
	fn := binary.LittleEndian.Uint16(wire[8:10])
	length := int(binary.LittleEndian.Uint16(wire[10:12]))
	if fn > 63 || length != len(wire)-16 {
		return 0, nil, false
	}
	return fn, wire[16:], true
}
func peerFor(peers device.Peers, port string) device.PeerID {
	var id device.PeerID
	for _, peer := range peers.List() {
		if peer.Port == port {
			if id != "" {
				return ""
			}
			id = peer.ID
		}
	}
	return id
}

type Client struct {
	// Frontend-thread scratch; asynchronous transport owns its own copy.
	txWire         []byte
	peers          device.Peers
	function       uint16
	role           string
	closed         bool
	onClose        func()
	onDiscard      func()
	receiveReady   func() bool
	onReceiveReady func(func() bool)
	// server and serverResolved cache peerFor(peers, role): role never
	// changes after construction, and peer membership is fixed once peers
	// is built, so this only needs resolving once instead of calling
	// List() - and its fresh-slice allocation - on every send and receive.
	server         device.PeerID
	serverResolved bool
}

// resolvedServer is peerFor(c.peers, c.role), cached after the first call.
func (c *Client) resolvedServer() device.PeerID {
	if !c.serverResolved {
		c.server = peerFor(c.peers, c.role)
		c.serverResolved = true
	}
	return c.server
}

func NewClient(peers device.Peers, function uint16) *Client {
	return &Client{peers: peers, function: function, role: "server"}
}
func (c *Client) TryTransmit(frame []byte) bool {
	return c.TransmitResult(frame) == device.SendQueued
}

// TransmitResult preserves the transport's admission outcome. A rejected frame
// remains owned by the caller; this is not a delivery acknowledgement.
func (c *Client) TransmitResult(frame []byte) device.SendResult {
	if c.closed {
		return device.SendDisconnected
	}
	wire := encodeInto(c.txWire, c.function, frame)
	if wire == nil {
		return device.SendInvalid
	}
	c.txWire = wire
	server := c.resolvedServer()
	if server == "" {
		return device.SendDisconnected
	}
	return c.peers.TrySend(server, wire)
}

func (c *Client) TryReceive() ([]byte, bool) {
	if c.closed {
		return nil, false
	}
	server := c.resolvedServer()
	for range 32 {
		message, ok := c.peers.TryReceive()
		if !ok {
			return nil, false
		}
		fn, frame, valid := decode(message.Data)
		if valid && message.From == server && fn == c.function && (c.receiveReady == nil || c.receiveReady()) {
			copy(message.Data, frame)
			return message.Data[:len(frame)], true
		}
		device.ReleasePacketConsume(message.Data)
	}
	notifyPeers(c.peers)
	return nil, false
}

// SetReceiveReady gates packet ingress without changing the route or control
// traffic. The predicate runs on the frontend thread and must not perform DMA.
func (c *Client) SetReceiveReady(ready func() bool) {
	c.receiveReady = ready
	if c.onReceiveReady != nil {
		c.onReceiveReady(ready)
	}
}

func (c *Client) Close() {
	if !c.closed {
		c.closed = true
		if c.onClose != nil {
			c.onClose()
		}
	}
}

// Discard releases queued packets on reset or link down without closing the route.
func (c *Client) Discard() {
	if !c.closed && c.onDiscard != nil {
		c.onDiscard()
	}
}

// Functions routes packets to bounded independent queues. Overflow drops only
// the arriving packet for the full function, never stalls the shared transport.
type Functions struct {
	peerBuffer   []device.PeerInfo
	dispatcher   device.Notifier
	connected    map[device.PeerID]bool
	statistics   *statistics.Collection
	rejected     *statistics.Counters
	stats        [64]*statistics.Counters
	peers        device.Peers
	active       [64]bool
	receiveReady [64]func() bool
	queues       [64][]device.Message
	queueBuffers [64][]device.Message
	notifiers    [64]device.Notifier
	waiting      [64]bool
	routes       map[functionRoute]uint16
	// portByID and idByPort cache peers.List()'s membership, in both
	// directions. Peer membership is fixed once Peers is constructed (only
	// its per-member Connected status can change later, which neither of
	// these read), so resolving it once here avoids calling List() - and its
	// fresh-slice allocation - on every demultiplexed message.
	portByID map[device.PeerID]string
	idByPort map[string]device.PeerID
}

// resolvePeers populates portByID and idByPort from peers.List() the first
// time either is needed. idByPort stores "" for a port shared by more than
// one peer, matching peerFor's ambiguous-port contract.
func (f *Functions) resolvePeers() {
	if f.portByID != nil {
		return
	}
	f.portByID = make(map[device.PeerID]string)
	f.idByPort = make(map[string]device.PeerID)
	seen := make(map[string]bool)
	for _, member := range f.peers.List() {
		f.portByID[member.ID] = member.Port
		if seen[member.Port] {
			f.idByPort[member.Port] = ""
		} else {
			f.idByPort[member.Port] = member.ID
			seen[member.Port] = true
		}
	}
}

// portFor resolves a peer ID to its port.
func (f *Functions) portFor(id device.PeerID) string {
	f.resolvePeers()
	return f.portByID[id]
}

// peerFor resolves a port to its unique peer ID, or "" if the port is
// unassigned or shared by more than one peer.
func (f *Functions) peerFor(port string) device.PeerID {
	f.resolvePeers()
	return f.idByPort[port]
}

type functionRoute struct {
	role     string
	function uint16
}

func NewFunctions(peers device.Peers) *Functions { return &Functions{peers: peers} }
func (f *Functions) SetStatistics(c *statistics.Collection) {
	f.statistics = c
	f.rejected = c.Group("transport/rejected")
}
func (f *Functions) SetNotifier(function uint16, notifier device.Notifier) {
	f.notifiers[function] = notifier
}
func (f *Functions) Reset() {
	for slot, queue := range f.queues {
		for _, msg := range queue {
			device.ReleasePacketConsume(msg.Data)
		}
		f.stats[slot].Add(statistics.ResetDrops, uint64(len(queue)))
	}
	f.queues = [64][]device.Message{}
	f.queueBuffers = [64][]device.Message{}
	for _, stats := range f.stats {
		stats.Queue(0)
		stats.Blocked(false)
		stats.Add(statistics.Resets, 1)
	}
	f.wakeSenders()
}
func (f *Functions) Discard(function uint16) {
	if function < 64 {
		f.stats[function].Add(statistics.DiscardDrops, uint64(len(f.queues[function])))
		for _, msg := range f.queues[function] {
			device.ReleasePacketConsume(msg.Data)
		}
		clear(f.queues[function])
		f.queues[function] = nil
		f.queueBuffers[function] = nil
		f.stats[function].Queue(0)
		f.stats[function].Blocked(false)
		f.waiting[function] = false
		f.wakeSenders()
	}
}

func (f *Functions) wakeSenders() {
	for function, waiting := range f.waiting {
		if waiting && f.notifiers[function] != nil {
			f.notifiers[function].Notify()
		}
	}
}
func (f *Functions) Open(function uint16) (*Client, error) {
	return f.OpenPeer(function, function, "server")
}

// OpenPeer separates the local queue slot from the authenticated remote role
// and wire function. The DPU's uplink and host PF both use wire function zero.
func (f *Functions) OpenPeer(slot, function uint16, role string) (*Client, error) {
	route := functionRoute{role, function}
	_, exists := f.routes[route]
	if slot >= 64 || function >= 64 || f.active[slot] || exists || (role != "server" && role != "host" && role != "dpu") {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "Device packet function is unavailable or already open"}
	}
	if f.routes == nil {
		f.routes = make(map[functionRoute]uint16)
	}
	f.routes[route] = slot
	f.active[slot] = true
	f.stats[slot] = f.statistics.Group("transport/" + strconv.Itoa(int(slot)))
	f.stats[slot].Capacity(limits.SoftwareQueueDepth)
	// Each frame is one atomic peer message, independent of other functions.
	c := &Client{peers: functionPeers{f, slot}, function: function, role: role}
	c.onDiscard = func() { f.Discard(slot) }
	c.onReceiveReady = func(ready func() bool) { f.receiveReady[slot] = ready }
	c.onClose = func() {
		f.Discard(slot)
		delete(f.routes, route)
		f.active[slot] = false
		f.notifiers[slot] = nil
		f.receiveReady[slot] = nil
	}
	return c, nil
}

type functionPeers struct {
	owner    *Functions
	function uint16
}

func (p functionPeers) Notify() {
	if n := p.owner.notifiers[p.function]; n != nil {
		n.Notify()
	}
}

func (p functionPeers) List() []device.PeerInfo { return p.owner.peers.List() }
func (p functionPeers) AppendPeers(dst []device.PeerInfo) []device.PeerInfo {
	return device.AppendPeers(p.owner.peers, dst)
}
func (p functionPeers) TrySend(to device.PeerID, data []byte) device.SendResult {
	f := p.owner
	result := f.peers.TrySend(to, data)
	f.stats[p.function].Blocked(result == device.SendFull)
	f.waiting[p.function] = result == device.SendFull || (f.dispatcher != nil && result == device.SendDisconnected)
	if result == device.SendQueued || (f.dispatcher == nil && result == device.SendDisconnected) {
		f.wakeSenders()
	}
	return result
}
func (p functionPeers) TryReceive() (device.Message, bool) {
	f := p.owner
	for range 64 {
		if len(f.queues[p.function]) != 0 {
			message := f.queues[p.function][0]
			f.queues[p.function][0] = device.Message{}
			f.queues[p.function] = f.queues[p.function][1:]
			f.stats[p.function].Add(statistics.QueueDelivered, 1)
			f.stats[p.function].Queue(uint64(len(f.queues[p.function])))
			return message, true
		}
		if f.dispatcher != nil {
			return device.Message{}, false
		}
		message, ok := f.peers.TryReceive()
		if !ok {
			return device.Message{}, false
		}
		if function, queued := f.routeConsume(message); queued && function != p.function {
			if n := f.notifiers[function]; n != nil {
				n.Notify()
			}
		}
	}
	p.Notify()
	return device.Message{}, false
}

func notifyPeers(peers device.Peers) {
	if n, ok := peers.(interface{ Notify() }); ok {
		n.Notify()
	}
}

func (f *Functions) route(message device.Message) (uint16, bool) {
	wireFunction, _, valid := decode(message.Data)
	role := f.portFor(message.From)
	function, routed := f.routes[functionRoute{role, wireFunction}]

	rejected := f.rejected
	if !valid {
		rejected.Add(statistics.RXMalformedDrops, 1)
		return 0, false
	}
	if role == "" || message.From != f.peerFor(role) {
		rejected.Add(statistics.RXWrongPeerDrops, 1)
		return 0, false
	}
	if !routed || !f.active[function] {
		rejected.Add(statistics.RXUnroutedDrops, 1)
		return 0, false
	}
	if valid && routed && message.From == f.peerFor(role) && f.active[function] {
		// A down VF need never run its receive callback again. Check its
		// policy while demultiplexing, before it can accumulate packets.
		if ready := f.receiveReady[function]; ready != nil && !ready() {
			if len(f.queues[function]) != 0 {
				f.Discard(function)
			}
			f.stats[function].Add(statistics.RXLinkDownDrops, 1)
			return 0, false
		}
		if len(f.queues[function]) >= limits.SoftwareQueueDepth {
			// A VF may never drain (for example, while its link is down).
			// Holding its overflow would block the PF and every other VF.
			f.stats[function].Add(statistics.QueueFullDrops, 1)
			return 0, false
		}
		// Keep the backing array as the active FIFO advances. Compact only
		// with enough free space to keep the source and destination disjoint.
		queue := f.queues[function]
		buffer := f.queueBuffers[function]
		if len(queue) == cap(queue) {
			if len(queue)+1 <= cap(buffer)/2 {
				reused := buffer[:len(queue)]
				copy(reused, queue)
				clear(queue)
				queue = reused
			} else {
				queue = slices.Grow(queue, len(queue)+2)
				f.queueBuffers[function] = queue[:0]
			}
		}
		f.queues[function] = append(queue, message)
		f.stats[function].Add(statistics.QueueAccepted, 1)
		f.stats[function].Queue(uint64(len(f.queues[function])))
		return function, true
	}
	return 0, false
}

// SetDispatcher makes the parent frontend the sole packet demultiplexer. Child
// callbacks consume their own queues. Call before attaching the parent/children.
func (f *Functions) SetDispatcher(n device.Notifier) {
	f.dispatcher = n
	f.connected = make(map[device.PeerID]bool)
	f.peerBuffer = device.AppendPeers(f.peers, f.peerBuffer[:0])
	for _, peer := range f.peerBuffer {
		f.connected[peer.ID] = peer.Connected
	}
}

// Dispatch runs on the shared frontend thread even when the PF has no guest
// receive queue. It routes one bounded batch and coalesces destination hints.
// The caller services function zero itself after dispatch, so do not re-wake it.
func (f *Functions) Dispatch() {
	if f.dispatcher == nil {
		return
	}
	var ready uint64
	changed := false
	f.peerBuffer = device.AppendPeers(f.peers, f.peerBuffer[:0])
	for _, peer := range f.peerBuffer {
		if f.connected[peer.ID] != peer.Connected {
			changed = true
			f.connected[peer.ID] = peer.Connected
		}
	}
	for function := range f.active {
		if f.active[function] && (changed || f.waiting[function]) {
			ready |= uint64(1) << function
		}
	}
	exhausted := true
	for range 256 {
		message, ok := f.peers.TryReceive()
		if !ok {
			exhausted = false
			break
		}
		if function, queued := f.routeConsume(message); queued {
			ready |= uint64(1) << function
		}
	}
	for function := 1; function < len(f.notifiers); function++ {
		if ready&(uint64(1)<<function) != 0 && f.notifiers[function] != nil {
			f.notifiers[function].Notify()
		}
	}
	if exhausted {
		f.dispatcher.Notify()
	}
}

// TransmitConsume consumes a frame. Framing may move bytes within its capacity;
// neither the frame nor any alias may be used after this call, on any result.
func (c *Client) TransmitConsume(frame []byte) device.SendResult {
	if c.closed {
		device.ReleasePacketConsume(frame)
		return device.SendDisconnected
	}
	if len(frame) < 14 || len(frame) > MaxFrame || c.function > 63 {
		device.ReleasePacketConsume(frame)
		return device.SendInvalid
	}
	server := c.resolvedServer()
	if server == "" {
		device.ReleasePacketConsume(frame)
		return device.SendDisconnected
	}
	size := len(frame)
	var wire []byte
	if cap(frame) >= size+16 {
		wire = frame[:size+16]
		copy(wire[16:], frame)
	} else {
		wire = device.AcquirePacket(size + 16)
		copy(wire[16:], frame)
		device.ReleasePacketConsume(frame)
	}
	copy(wire, magic)
	clear(wire[12:16])
	binary.LittleEndian.PutUint16(wire[8:10], c.function)
	binary.LittleEndian.PutUint16(wire[10:12], uint16(size)) // #nosec G115 -- frame length is validated above as 14..MaxFrame (9238), within uint16.
	return device.SendConsume(c.peers, server, wire)
}

func (c channel) SendConsume(to device.PeerID, data []byte) device.SendResult {
	return device.SendConsume(c.router.peers, to, data)
}

func (p functionPeers) SendConsume(to device.PeerID, data []byte) device.SendResult {
	f := p.owner
	result := device.SendConsume(f.peers, to, data)
	f.stats[p.function].Blocked(result == device.SendFull)
	f.waiting[p.function] = result == device.SendFull || (f.dispatcher != nil && result == device.SendDisconnected)
	if result == device.SendQueued || (f.dispatcher == nil && result == device.SendDisconnected) {
		f.wakeSenders()
	}
	return result
}

// routeConsume transfers a message into its function queue or releases a drop.
func (f *Functions) routeConsume(message device.Message) (uint16, bool) {
	function, queued := f.route(message)
	if !queued {
		device.ReleasePacketConsume(message.Data)
	}
	return function, queued
}
