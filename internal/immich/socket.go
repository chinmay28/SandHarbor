package immich

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

// Immich's page keeps a socket.io connection open to its server, over a
// WebSocket and nothing else. It is how the page learns that an upload has
// landed, and a page that cannot open one shows the server as offline.
//
// What is here is the least of socket.io that keeps that page content: the
// engine.io handshake and heartbeat, the namespace connect, and events from
// the server to the page. Nothing the page sends is acted on.
//
// A socket never counts as use of the library. It is opened by a live
// session and is closed at the first heartbeat that finds the session gone,
// so a tab left open neither keeps a vault unlocked nor hears about what
// happens in it afterwards.

const (
	socketPingInterval = 25 * time.Second
	socketPingTimeout  = 20 * time.Second
)

// The engine.io packet types, and socket.io's inside a message.
const (
	enginePing    = "2"
	enginePong    = "3"
	engineClose   = "1"
	socketConnect = "40"
	socketLeave   = "41"
	socketEvent   = "42"
)

type socketHub struct {
	// pingEvery and pingWait are the heartbeat: how often a page is pinged
	// and how long it is given to answer.
	pingEvery, pingWait time.Duration

	mu    sync.Mutex
	conns map[*socketConn]struct{}
}

type socketConn struct {
	ws    *websocket.Conn
	token string

	// write serializes sends: a heartbeat and an event may come at once.
	write sync.Mutex
}

func newSocketHub() *socketHub {
	return &socketHub{pingEvery: socketPingInterval, pingWait: socketPingTimeout, conns: map[*socketConn]struct{}{}}
}

func (c *socketConn) send(packet string) error {
	c.write.Lock()
	defer c.write.Unlock()
	_ = c.ws.SetWriteDeadline(time.Now().Add(socketPingTimeout))
	return websocket.Message.Send(c.ws, packet)
}

func socketID() string {
	var b [10]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// handler upgrades a request to a socket, for a live session asking from the
// page's own origin.
func (h *socketHub) handler(sessions Sessions) http.HandlerFunc {
	server := websocket.Server{
		Handshake: func(cfg *websocket.Config, r *http.Request) error {
			if origin := r.Header.Get("Origin"); origin != "" && !originIsHost(origin, r.Host) {
				return errors.New("cross-origin socket rejected")
			}
			return nil
		},
		Handler: func(ws *websocket.Conn) { h.serve(ws, sessions) },
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			fail(w, http.StatusBadRequest, "only the websocket transport is served")
			return
		}
		if !sessions.Peek(tokenOf(r)) {
			fail(w, http.StatusUnauthorized, "Authentication required")
			return
		}
		server.ServeHTTP(w, r)
	}
}

func (h *socketHub) serve(ws *websocket.Conn, sessions Sessions) {
	conn := &socketConn{ws: ws, token: tokenOf(ws.Request())}
	defer ws.Close()

	open, _ := json.Marshal(map[string]any{
		"sid": socketID(), "upgrades": []string{},
		"pingInterval": h.pingEvery.Milliseconds(), "pingTimeout": h.pingWait.Milliseconds(),
		"maxPayload": 1 << 20,
	})
	if conn.send("0"+string(open)) != nil {
		return
	}

	h.mu.Lock()
	h.conns[conn] = struct{}{}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.conns, conn)
		h.mu.Unlock()
	}()

	// The heartbeat: a ping every interval for as long as the session lives.
	done := make(chan struct{})
	defer close(done)
	go func() {
		tick := time.NewTicker(h.pingEvery)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				if !sessions.Peek(conn.token) || conn.send(enginePing) != nil {
					ws.Close()
					return
				}
			}
		}
	}()

	for {
		_ = ws.SetReadDeadline(time.Now().Add(h.pingEvery + h.pingWait))
		var packet string
		if err := websocket.Message.Receive(ws, &packet); err != nil {
			return
		}
		switch {
		case packet == engineClose, strings.HasPrefix(packet, socketLeave):
			return
		case strings.HasPrefix(packet, socketConnect):
			ack, _ := json.Marshal(map[string]string{"sid": socketID()})
			if conn.send(socketConnect+string(ack)) != nil {
				return
			}
			// What Immich's server says first: which version it is, which
			// the page shows beside "Server Online".
			if conn.send(eventPacket("on_server_version", versionDTO())) != nil {
				return
			}
		case packet == enginePing:
			if conn.send(enginePong) != nil {
				return
			}
		}
	}
}

// eventPacket is a socket.io event as it goes on the wire.
func eventPacket(event string, payload any) string {
	packet, _ := json.Marshal([]any{event, payload})
	return socketEvent + string(packet)
}

// emit sends an event to every page whose session is still live.
func (h *socketHub) emit(sessions Sessions, event string, payload any) {
	packet := eventPacket(event, payload)
	h.mu.Lock()
	conns := make([]*socketConn, 0, len(h.conns))
	for c := range h.conns {
		conns = append(conns, c)
	}
	h.mu.Unlock()
	for _, c := range conns {
		if !sessions.Peek(c.token) || c.send(packet) != nil {
			c.ws.Close()
		}
	}
}
