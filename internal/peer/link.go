package peer

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/TakashiSasaki/hostmesh-mcp/internal/status"
	wire "github.com/TakashiSasaki/hostmesh-mcp/proto/hoststatus/peer/v1"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	grpcpeer "google.golang.org/grpc/peer"
	"google.golang.org/protobuf/proto"
)

type stream interface {
	Context() context.Context
	Send(*wire.Frame) error
	Recv() (*wire.Frame, error)
}

type outgoingFrame struct {
	frame    *wire.Frame
	deadline time.Time
}

type link struct {
	owner            *Peer
	ctx              context.Context
	stop             context.CancelFunc
	id               string
	initiator        string
	remote           string
	supportsServices bool
	supportsHistory  bool
	tx               chan outgoingFrame
	// Reachability is protected by owner.mu.
	reachable   map[string]bool
	reportedAt  time.Time
	renewalPath []string

	mu       sync.Mutex
	renewals map[string]*renewalPipe
	pending  map[string]chan *wire.StatusResponse
	incoming map[string]context.CancelFunc
}

func (p *Peer) Link(s grpc.BidiStreamingServer[wire.Frame, wire.Frame]) error {
	p.runStream(s, "", "", "", nil)
	return nil
}

func (p *Peer) connect(endpoint, expectedID, seed string, ready func()) bool {
	var creds credentials.TransportCredentials = insecure.NewCredentials()
	if p.config.TLS != nil {
		creds = credentials.NewTLS(p.config.TLS.transport(false))
	}
	c, err := grpc.NewClient("passthrough:///"+endpoint,
		grpc.WithTransportCredentials(creds),
		grpc.WithContextDialer(p.dial),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(maxFrame), grpc.MaxCallSendMsgSize(maxFrame)))
	if err != nil {
		return false
	}
	defer c.Close()
	ctx, cancel := context.WithCancel(p.ctx)
	defer cancel()
	timer := time.AfterFunc(handshakeTimeout, cancel)
	defer timer.Stop()
	s, err := wire.NewPeeringClient(c).Link(ctx)
	if err != nil {
		return false
	}
	return p.runStream(s, uuid.NewString(), expectedID, seed, func() { timer.Stop(); ready() })
}

func hello(self status.Node, id string) *wire.Frame {
	sections := status.SupportedSections()
	return &wire.Frame{Body: &wire.Frame_Hello{Hello: &wire.Hello{Version: 1, LinkId: id, Node: nodeToWire(self), Sections: sections}}}
}

func (p *Peer) runStream(s stream, id, expectedID, seed string, established func()) bool {
	ctx, stop := context.WithCancel(s.Context())
	unsubscribe := context.AfterFunc(p.ctx, stop)
	defer unsubscribe()
	defer stop()
	l := &link{owner: p, ctx: ctx, stop: stop, id: id, tx: make(chan outgoingFrame, queueSize),
		renewals: make(map[string]*renewalPipe), pending: make(map[string]chan *wire.StatusResponse), incoming: make(map[string]context.CancelFunc)}
	rx := make(chan *wire.Frame)
	go func() {
		defer stop()
		for {
			msg, err := s.Recv()
			if err != nil {
				return
			}
			select {
			case rx <- msg:
			case <-ctx.Done():
				return
			}
		}
	}()
	go l.write(s)
	self := p.dir.Self()
	if id != "" {
		l.initiator = self.ID
		l.send(hello(self, id))
	}
	timer := time.NewTimer(handshakeTimeout)
	defer timer.Stop()
	var first *wire.Frame
	select {
	case first = <-rx:
	case <-timer.C:
		return false
	case <-ctx.Done():
		return false
	}
	h := first.GetHello()
	if h == nil || h.Version != 1 || !validID(h.LinkId) || id != "" && h.LinkId != id {
		return false
	}
	l.supportsServices = slices.Contains(h.Sections, "services")
	l.supportsHistory = slices.Contains(h.Sections, "history")
	n, err := nodeFromWire(h.Node)
	if err != nil || n.ID == self.ID || p.denied(n.ID) || expectedID != "" && n.ID != expectedID {
		return false
	}
	if security := p.config.TLS; security != nil {
		peerInfo, ok := grpcpeer.FromContext(s.Context())
		if !ok {
			return false
		}
		info, ok := peerInfo.AuthInfo.(credentials.TLSInfo)
		if !ok || len(info.State.VerifiedChains) == 0 {
			return false
		}
		chain := info.State.VerifiedChains[0]
		certID, err := CertificateNodeID(chain[0])
		if err != nil || certID != n.ID {
			return false
		}
		until := chainExpiry(chain)
		if security.validUntil.Before(until) {
			until = security.validUntil
		}
		if !time.Now().Before(until) {
			return false
		}
		expiry := time.AfterFunc(time.Until(until), stop)
		defer expiry.Stop()
	}
	l.remote = n.ID
	if err := p.importRecords([]status.Node{n}); err != nil {
		p.log.Error("save peer record", "err", err)
		return false
	}
	if id == "" {
		l.id, l.initiator = h.LinkId, n.ID
		l.send(hello(self, l.id))
	}
	registered := p.register(l, seed)
	if established != nil {
		established()
	}
	if !registered {
		return false
	}
	p.markDirty()
	defer p.unregister(l)
	heartbeat := time.NewTicker(heartbeatInterval)
	defer heartbeat.Stop()
	expiration := time.NewTimer(silenceTimeout)
	defer expiration.Stop()
	for {
		select {
		case frame := <-rx:
			if !l.receive(frame) {
				return true
			}
			expiration.Reset(silenceTimeout)
			p.mu.Lock()
			if p.links[l.remote] == l {
				p.seen[l.remote] = time.Now().UTC()
			}
			p.mu.Unlock()
		case <-heartbeat.C:
			l.send(&wire.Frame{Body: &wire.Frame_Heartbeat{Heartbeat: &wire.Heartbeat{}}})
		case <-expiration.C:
			return true
		case <-ctx.Done():
			return true
		}
	}
}

func (p *Peer) register(l *link, seed string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if seed != "" {
		p.seedIDs[seed] = l.remote
	}
	if old := p.links[l.remote]; old != nil && old.ctx.Err() == nil {
		if old.initiator < l.initiator || old.initiator == l.initiator && old.id <= l.id {
			return false
		}
		old.stop()
	}
	p.links[l.remote] = l
	p.seen[l.remote] = time.Now().UTC()
	return true
}

func (p *Peer) unregister(l *link) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.links[l.remote] == l {
		delete(p.links, l.remote)
		p.markDirty()
	}
}

func (l *link) send(f *wire.Frame) bool { return l.enqueue(outgoingFrame{frame: f}) }

func (l *link) enqueue(f outgoingFrame) bool {
	select {
	case <-l.ctx.Done():
		return false
	case l.tx <- f:
		return true
	default:
		l.stop()
		return false
	}
}

func (l *link) write(s stream) {
	defer l.stop()
	for {
		select {
		case <-l.ctx.Done():
			return
		case item := <-l.tx:
			if !item.deadline.IsZero() {
				left := time.Until(item.deadline)
				if left <= 0 {
					continue
				}
				item.frame.GetStatusRequest().TimeoutMs = uint32(max(left.Milliseconds(), 1))
			}
			if err := s.Send(item.frame); err != nil {
				return
			}
		}
	}
}

func (l *link) receive(frame *wire.Frame) bool {
	switch b := frame.Body.(type) {
	case *wire.Frame_Renewal:
		return l.receiveRenewal(b.Renewal)
	case *wire.Frame_Heartbeat:
		return true
	case *wire.Frame_Reachability:
		return l.receiveReachability(b.Reachability)
	case *wire.Frame_Inventory:
		return l.receiveInventory(b.Inventory)
	case *wire.Frame_RecordRequest:
		return l.sendRecords(b.RecordRequest)
	case *wire.Frame_Records:
		return l.receiveRecords(b.Records)
	case *wire.Frame_StatusRequest:
		return l.startRequest(b.StatusRequest)
	case *wire.Frame_StatusResponse:
		resp := b.StatusResponse
		if resp == nil || !validID(resp.Id) {
			return false
		}
		l.mu.Lock()
		ch := l.pending[resp.Id]
		l.mu.Unlock()
		if ch != nil {
			select {
			case ch <- resp:
			default:
			}
		}
		return true
	case *wire.Frame_Cancel:
		if b.Cancel == nil || !validID(b.Cancel.Id) {
			return false
		}
		l.mu.Lock()
		cancel := l.incoming[b.Cancel.Id]
		l.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return true
	default:
		return false
	}
}

func (l *link) query(ctx context.Context, target string, q status.Query, origin string) (status.Result, error) {
	if !l.supportsHistory && slices.Contains(q.Sections, "history") {
		return status.Result{}, status.Error("UNSUPPORTED_SECTION", "history requires 0.0.44 or later on the target and any relay; retry without history or upgrade the path")
	}
	if !l.supportsServices && slices.Contains(q.Sections, "services") {
		return status.Result{}, status.Error("UNSUPPORTED_SECTION", "services requires 0.0.42 or later on the target and any relay; retry without services or upgrade the path")
	}
	id := uuid.NewString()
	reply := make(chan *wire.StatusResponse, 1)
	l.mu.Lock()
	if len(l.pending) >= maxRequests {
		l.mu.Unlock()
		return status.Result{}, status.Error("BUSY", "peer request window is full")
	}
	l.pending[id] = reply
	l.mu.Unlock()
	defer func() { l.mu.Lock(); delete(l.pending, id); l.mu.Unlock() }()
	deadline, _ := ctx.Deadline()
	f := &wire.Frame{Body: &wire.Frame_StatusRequest{StatusRequest: &wire.StatusRequest{
		Id: id, TargetId: target, Sections: q.Sections, OriginId: origin,
		ProcessSort: q.ProcessSort, ProcessLimit: q.ProcessLimit,
	}}}
	if !l.enqueue(outgoingFrame{frame: f, deadline: deadline}) {
		return status.Result{}, status.Error("UNREACHABLE", "peer link closed")
	}
	select {
	case resp := <-reply:
		if resp.ErrorCode != "" {
			return status.Result{}, &status.Failure{
				Code: resp.ErrorCode, Message: resp.ErrorMessage, SectionErrors: resp.SectionErrors,
			}
		}
		var r status.Result
		if err := json.Unmarshal(resp.ResultJson, &r); err != nil || r.Node.ID != target || r.ObservedAt.IsZero() {
			return status.Result{}, status.Error("UNREACHABLE", "invalid peer result")
		}
		if procs := r.Sections.Processes; procs != nil {
			// Older collectors and relays silently drop new options. Their
			// CPU top 100 is not a valid input for a memory ranking.
			if procs.SortedBy == "" {
				procs.SortedBy = "cpu"
			}
			if procs.SortedBy != q.ProcessOrder() {
				return status.Result{}, status.Error("UNSUPPORTED_PROCESS_SORT", "process order not confirmed; for memory order upgrade the target and any relay to 0.0.40 or later")
			}
			if limit := q.MaxProcesses(); len(procs.Items) > limit {
				procs.Items = procs.Items[:limit]
				procs.Truncated = true
			}
		}
		return r, nil
	case <-ctx.Done():
		l.send(&wire.Frame{Body: &wire.Frame_Cancel{Cancel: &wire.Cancel{Id: id}}})
		return status.Result{}, ctx.Err()
	case <-l.ctx.Done():
		return status.Result{}, status.Error("UNREACHABLE", "peer link closed")
	}
}

func (l *link) startRequest(req *wire.StatusRequest) bool {
	if req == nil || !validID(req.Id) || !validID(req.TargetId) || req.TimeoutMs == 0 || req.OriginId != "" && !validID(req.OriginId) {
		return false
	}
	l.mu.Lock()
	if l.incoming[req.Id] != nil {
		l.mu.Unlock()
		return false
	}
	if len(l.incoming) >= maxRequests {
		l.mu.Unlock()
		l.reply(req.Id, status.Result{}, status.Error("BUSY", "peer request window is full"))
		return true
	}
	ctx, cancel := context.WithTimeout(l.ctx, min(time.Duration(req.TimeoutMs)*time.Millisecond, requestTimeout))
	l.incoming[req.Id] = cancel
	l.mu.Unlock()
	go func() {
		defer func() {
			cancel()
			l.mu.Lock()
			delete(l.incoming, req.Id)
			l.mu.Unlock()
		}()
		start := time.Now()
		r, err := l.owner.serveRequest(ctx, l.remote, req)
		err = l.reply(req.Id, r, err)
		l.owner.audit(l.remote, req.TargetId, req.Sections, r, err, time.Since(start))
	}()
	return true
}

func (l *link) reply(id string, r status.Result, err error) error {
	resp := &wire.StatusResponse{Id: id}
	frame := &wire.Frame{Body: &wire.Frame_StatusResponse{StatusResponse: resp}}
	if err == nil {
		resp.ResultJson, err = json.Marshal(r)
	}
	if err != nil {
		resp.ResultJson = nil
		f := failure(err)
		resp.ErrorCode, resp.ErrorMessage, resp.SectionErrors = f.Code, f.Message, f.SectionErrors
	}
	if proto.Size(frame) > maxFrame {
		f := status.Error("RESULT_TOO_LARGE", "status result exceeds the peer frame size limit")
		resp.ResultJson, resp.SectionErrors = nil, nil
		resp.ErrorCode, resp.ErrorMessage = f.Code, f.Message
		err = f
	}
	l.send(frame)
	return err
}
