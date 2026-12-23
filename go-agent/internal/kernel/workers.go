package kernel

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// Private socketpairs are created before accepting any network input. Only
// the adjacent role inherits an endpoint. Never accept a command line,
// nft script, path, table name or counter seed on the metering channel.
type controller interface {
	Apply(ApplyRequest) (State, error)
	ConfirmReceipt(string) error
	Control(string, string) (State, error)
	Status(string) Status
	Restore()
	Shutdown()
	Uninstall() error
}

type counterStore interface {
	available() error
	verifyPorts([]Port) error
	pendingPrior([]Port, string) (nftSyncResult, bool, error)
	syncForScope([]Port, bool, string) (nftSyncResult, error)
	confirmReceipt(string) error
	read() ([]Counter, string, error)
	removeTables() error
}

func (n *nftCounters) available() error {
	if n.stateErr != nil {
		return n.stateErr
	}
	return nftAvailable()
}

var service controller

func Active() controller {
	if service != nil {
		return service
	}
	return Default()
}

type link struct {
	sync.Mutex
	conn net.Conn
}

const maxFrame = 32 << 20

func sendFrame(w io.Writer, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(data) > maxFrame {
		return errors.New("节点内部消息过大")
	}
	if err = binary.Write(w, binary.BigEndian, uint32(len(data))); err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

func readFrame(r io.Reader, limit uint32, value any) error {
	var size uint32
	if err := binary.Read(r, binary.BigEndian, &size); err != nil {
		return err
	}
	if size == 0 || size > limit {
		return errors.New("无效的节点内部消息长度")
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(r, data); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(value); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("多余的节点内部消息")
	}
	return nil
}

type reply struct {
	Error  string
	State  State
	Status Status
}

func (l *link) call(req any) (reply, error) {
	l.Lock()
	defer l.Unlock()
	var out reply
	err := l.conn.SetDeadline(time.Now().Add(45 * time.Second))
	if err == nil {
		err = sendFrame(l.conn, req)
	}
	if err == nil {
		err = readFrame(l.conn, maxFrame, &out)
	}
	if err != nil {
		l.conn.Close() // never associate a late reply with the next request
		return reply{}, fmt.Errorf("节点组件通信失败: %w", err)
	}
	if out.Error != "" {
		return out, errors.New(out.Error)
	}
	return out, nil
}

func serve[T any](conn net.Conn, limit uint32, execute func(T) (reply, error)) error {
	defer conn.Close()
	for {
		var req T
		if err := readFrame(conn, limit, &req); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		out, err := execute(req)
		if err != nil {
			out.Error = err.Error()
		}
		if err = sendFrame(conn, out); err != nil {
			return err
		}
	}
}

type meterRequest struct {
	Op        string
	Ports     []Port
	Snapshot  bool
	Scope     string
	ReceiptID string
}
type meterClient struct{ link }

func (c *meterClient) available() error { _, err := c.call(meterRequest{Op: "probe"}); return err }
func (c *meterClient) verifyPorts(ports []Port) error {
	_, err := c.call(meterRequest{Op: "verify", Ports: ports})
	return err
}
func (c *meterClient) removeTables() error { _, err := c.call(meterRequest{Op: "clear"}); return err }
func (c *meterClient) read() ([]Counter, string, error) {
	out, err := c.call(meterRequest{Op: "read"})
	return out.Status.Counters, out.Status.Epoch, err
}
func (c *meterClient) pendingPrior(ports []Port, scope string) (nftSyncResult, bool, error) {
	out, err := c.call(meterRequest{Op: "prior", Ports: ports, Scope: scope})
	if err != nil || !out.State.PriorReceipt {
		return nftSyncResult{}, false, err
	}
	return nftSyncResult{
		flushed: out.State.FlushedCounters, flushedEpoch: out.State.FlushedEpoch,
		newCounters: out.State.NewCounters, receiptID: out.State.ReceiptID, prior: true,
	}, true, nil
}
func (c *meterClient) syncForScope(ports []Port, snapshot bool, scope string) (nftSyncResult, error) {
	out, err := c.call(meterRequest{Op: "sync", Ports: ports, Snapshot: snapshot, Scope: scope})
	return nftSyncResult{
		flushed: out.State.FlushedCounters, flushedEpoch: out.State.FlushedEpoch,
		newCounters: out.State.NewCounters, receiptID: out.State.ReceiptID, prior: out.State.PriorReceipt,
	}, err
}
func (c *meterClient) confirmReceipt(id string) error {
	_, err := c.call(meterRequest{Op: "confirm", ReceiptID: id})
	return err
}

func meterCommand(n counterStore, r meterRequest) (out reply, err error) {
	scoped := r.Op == "sync" || r.Op == "prior"
	if len(r.Scope) > 128 || (!scoped && r.Scope != "") ||
		(!scoped && r.Op != "verify" && r.Ports != nil) ||
		(r.Op != "sync" && r.Snapshot) || (r.Op != "confirm" && r.ReceiptID != "") {
		return out, errors.New("非法计费参数")
	}
	if scoped || r.Op == "verify" {
		if err := validateMeterPorts(r.Ports); err != nil {
			return out, err
		}
	}
	switch r.Op {
	case "confirm":
		if len(r.ReceiptID) != 32 {
			return out, errors.New("非法计量回执")
		}
		err = n.confirmReceipt(r.ReceiptID)
	case "probe":
		err = n.available()
	case "verify":
		err = n.verifyPorts(r.Ports)
	case "read":
		out.Status.Counters, out.Status.Epoch, err = n.read()
	case "clear":
		if err = n.available(); err == nil {
			err = n.removeTables()
		}
	case "prior":
		result, hasPrior, e := n.pendingPrior(r.Ports, r.Scope)
		if e != nil {
			return out, e
		}
		if hasPrior {
			out.State.FlushedCounters, out.State.FlushedEpoch, out.State.NewCounters = result.flushed, result.flushedEpoch, result.newCounters
			out.State.ReceiptID, out.State.PriorReceipt = result.receiptID, true
		}
	case "sync":
		result, e := n.syncForScope(r.Ports, r.Snapshot, r.Scope)
		if e != nil {
			return out, e
		}
		out.State.FlushedCounters, out.State.FlushedEpoch, out.State.NewCounters = result.flushed, result.flushedEpoch, result.newCounters
		out.State.ReceiptID, out.State.PriorReceipt = result.receiptID, result.prior
	default:
		err = errors.New("非法计费操作")
	}
	return
}

func validateMeterPorts(ports []Port) error {
	if err := (&ApplyRequest{Ports: ports}).validatePorts(); err != nil {
		return err
	}
	for _, p := range ports {
		switch p.Network {
		case "tcp", "udp", "tcp,udp", "udp,tcp":
		default:
			return errors.New("非法计费协议")
		}
	}
	return nil
}

func ServeMeter(conn net.Conn, dir string) error {
	n := newNftCounters(dir)
	return serve(conn, 1<<20, func(r meterRequest) (reply, error) { return meterCommand(n, r) })
}

type kernelRequest struct {
	Op, Type, Action string
	ReceiptID        string
	Apply            *ApplyRequest
}
type kernelClient struct{ link }

func ConnectWorker(conn net.Conn) error {
	c := &kernelClient{link{conn: conn}}
	if _, err := c.call(kernelRequest{Op: "ready"}); err != nil {
		return err
	}
	service = c
	return nil
}
func (c *kernelClient) Apply(r ApplyRequest) (State, error) {
	out, err := c.call(kernelRequest{Op: "apply", Apply: &r})
	return out.State, err
}
func (c *kernelClient) ConfirmReceipt(id string) error {
	_, err := c.call(kernelRequest{Op: "confirm", ReceiptID: id})
	return err
}
func (c *kernelClient) Control(typ, action string) (State, error) {
	out, err := c.call(kernelRequest{Op: "control", Type: typ, Action: action})
	return out.State, err
}
func (c *kernelClient) Status(logs string) Status {
	out, err := c.call(kernelRequest{Op: "status", Type: logs})
	if err != nil {
		return Status{NftError: err.Error(), NftSyncPending: true}
	}
	return out.Status
}
func (c *kernelClient) Restore() {
	if _, err := c.call(kernelRequest{Op: "restore"}); err != nil {
		fmt.Println(err)
	}
}
func (c *kernelClient) Shutdown() {
	_, _ = c.call(kernelRequest{Op: "shutdown"})
	c.conn.Close()
}
func (c *kernelClient) Uninstall() error {
	_, err := c.call(kernelRequest{Op: "uninstall"})
	return err
}

func ServeKernel(conn, meter net.Conn, bin string) error {
	defer meter.Close()
	m := Default()
	m.pinnedRealm = bin
	m.meter = &meterClient{link{conn: meter}}
	defer m.Shutdown()
	return serve(conn, maxFrame, func(r kernelRequest) (out reply, err error) {
		switch r.Op {
		case "ready":
			if err = verifyRealmBinary(bin); err == nil {
				err = m.meter.available()
			}
		case "restore":
			m.Restore()
		case "confirm":
			err = m.ConfirmReceipt(r.ReceiptID)
		case "apply":
			if r.Apply == nil {
				return out, errors.New("缺少内核参数")
			}
			out.State, err = m.Apply(*r.Apply)
		case "control":
			out.State, err = m.Control(r.Type, r.Action)
		case "status":
			out.Status = m.Status(r.Type)
		case "shutdown":
			m.Shutdown()
		case "uninstall":
			err = m.Uninstall()
		default:
			err = errors.New("非法内核操作")
		}
		return
	})
}
