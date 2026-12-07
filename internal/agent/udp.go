package agent

import (
	"context"
	"errors"
	"log"
	"net"
	"os"
	"probex/internal/tunnel"
	"sync"
	"time"
)

type udpTarget struct {
	conn *net.UDPConn
	last time.Time
}

func proxyUDP(ctx context.Context, stream *tunnel.Stream, target string, idle time.Duration) error {
	var mu sync.Mutex
	flows := map[uint64]*udpTarget{}
	var wg sync.WaitGroup
	stop := context.AfterFunc(ctx, func() { stream.Close() })
	defer stop()
	defer func() {
		stream.Close()
		mu.Lock()
		for id, f := range flows {
			delete(flows, id)
			f.conn.Close()
		}
		mu.Unlock()
		wg.Wait()
	}()
	closeFlow := func(id uint64, f *udpTarget, err error) {
		mu.Lock()
		active := flows[id] == f
		if active {
			delete(flows, id)
			f.conn.Close()
		}
		mu.Unlock()
		if active {
			log.Printf("UDP target flow %d: %v", id, err)
			stream.WriteDatagram(tunnel.Datagram{Flow: id, Close: true})
		}
	}
	for {
		d, err := stream.ReadDatagram()
		if err != nil {
			return err
		}
		mu.Lock()
		f := flows[d.Flow]
		if d.Close {
			if f != nil {
				delete(flows, d.Flow)
				f.conn.Close()
			}
			mu.Unlock()
			continue
		}
		if f != nil {
			f.last = time.Now()
		}
		mu.Unlock()
		if f == nil {
			dial, cancel := context.WithTimeout(ctx, 10*time.Second)
			conn, err := (&net.Dialer{}).DialContext(dial, "udp", target)
			cancel()
			if err != nil {
				log.Printf("UDP target flow %d: %v", d.Flow, err)
				if err := stream.WriteDatagram(tunnel.Datagram{Flow: d.Flow, Close: true}); err != nil {
					return err
				}
				continue
			}
			f = &udpTarget{conn: conn.(*net.UDPConn), last: time.Now()}
			mu.Lock()
			flows[d.Flow] = f
			mu.Unlock()
			wg.Add(1)
			go func(id uint64, f *udpTarget) {
				defer wg.Done()
				if err := f.conn.SetReadDeadline(time.Now().Add(idle)); err != nil {
					closeFlow(id, f, err)
					return
				}
				b := make([]byte, tunnel.MaxDatagram)
				for {
					n, err := f.conn.Read(b)
					if errors.Is(err, os.ErrDeadlineExceeded) {
						mu.Lock()
						deadline := f.last.Add(idle)
						expired := flows[id] == f && !time.Now().Before(deadline)
						if expired {
							delete(flows, id)
							f.conn.Close()
						}
						mu.Unlock()
						if expired {
							stream.WriteDatagram(tunnel.Datagram{Flow: id, Close: true})
							return
						}
						if err = f.conn.SetReadDeadline(deadline); err == nil {
							continue
						}
					}
					if err != nil {
						closeFlow(id, f, err)
						return
					}
					mu.Lock()
					active := flows[id] == f
					if active {
						f.last = time.Now()
					}
					mu.Unlock()
					if !active {
						return
					}
					if err := stream.WriteDatagram(tunnel.Datagram{Flow: id, Data: b[:n]}); err != nil {
						return
					}
				}
			}(d.Flow, f)
		}
		f.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err := f.conn.Write(d.Data); err != nil {
			closeFlow(d.Flow, f, err)
		}
	}
}
