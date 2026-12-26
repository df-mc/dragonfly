package server

import (
	"context"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"iter"
	"maps"
	"os"
	"os/signal"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/df-mc/dragonfly/server/internal/blockinternal"
	"github.com/df-mc/dragonfly/server/internal/iteminternal"
	"github.com/df-mc/dragonfly/server/internal/sliceutil"
	_ "github.com/df-mc/dragonfly/server/item" // Imported for maintaining correct initialisation order.
	"github.com/df-mc/dragonfly/server/player"
	"github.com/df-mc/dragonfly/server/player/chat"
	"github.com/df-mc/dragonfly/server/player/skin"
	"github.com/df-mc/dragonfly/server/session"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/go-gl/mathgl/mgl32"
	"github.com/go-gl/mathgl/mgl64"
	"github.com/google/uuid"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"golang.org/x/text/language"
)

// Server implements a Dragonfly server. It runs the main server loop and
// handles the connections of players trying to join the server.
type Server struct {
	conf     Config
	sessions *session.List

	once    sync.Once
	started atomic.Pointer[time.Time]

	world, nether, end *world.World

	customBlocks     []protocol.BlockEntry
	customItems      []protocol.ItemEntry
	customDimensions []protocol.DimensionDefinition

	listeners []Listener
	incoming  chan incoming
	closing   chan struct{}

	pmu    sync.RWMutex
	closed bool
	// p holds a map of all players currently spawned on the server. When they
	// leave, they are removed from the map.
	p map[uuid.UUID]*onlinePlayer
	// pending reserves the UUIDs of players that are not in p, but whose data is
	// in use: from before PlayerProvider.Load until they spawn, and from when
	// they leave until their data is saved and their session is closed.
	pending map[uuid.UUID]struct{}
	// admWg tracks in-flight connection admissions from before PlayerProvider.Load
	// until the player is either spawned in Accept or aborted.
	admWg sync.WaitGroup
	// pwg is a sync.WaitGroup used to wait for all players to be disconnected
	// before server shutdown, so that their data is saved properly.
	pwg sync.WaitGroup
	// connWg tracks the connections of all sessions until they are closed.
	connWg sync.WaitGroup
	// wg is used to wait for all Listeners to be closed and their respective
	// goroutines to be finished.
	wg sync.WaitGroup
}

// incoming holds data of a player that is connecting to the server.
type incoming struct {
	conf player.Config
	p    *onlinePlayer
	w    *world.World
}

// onlinePlayer holds the entity handle, session, XUID and name of a player.
type onlinePlayer struct {
	handle *world.EntityHandle
	s      *session.Session
	xuid   string
	name   string
}

// trackedConn is a session.Conn that reports to wg once it is closed. Sessions
// close their connection exactly once, in the background.
type trackedConn struct {
	session.Conn
	wg *sync.WaitGroup
}

// Close ...
func (c trackedConn) Close() error {
	defer c.wg.Done()
	return c.Conn.Close()
}

// New creates a Server using a default Config. The Server's worlds are created
// and connections from the Server's listeners may be accepted by calling
// Server.Listen() and Server.Accept() afterwards.
func New() *Server {
	var conf Config
	return conf.New()
}

// Listen starts running the server's listeners. Connections will be accepted
// until the listeners are closed using a call to Close. Once Listen is called,
// players may be accepted using Server.Accept().
func (srv *Server) Listen() {
	t := time.Now()
	srv.pmu.Lock()
	if srv.started.Load() != nil {
		srv.pmu.Unlock()
		panic("start server: already started")
	}
	srv.wg.Add(len(srv.listeners))
	srv.started.Store(&t)
	srv.pmu.Unlock()

	info, _ := debug.ReadBuildInfo()
	if info == nil {
		info = &debug.BuildInfo{GoVersion: "N/A", Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "N/A"}}}
	}
	revision := ""
	for _, set := range info.Settings {
		if set.Key == "vcs.revision" {
			revision = set.Value
		}
	}

	srv.conf.Log.Info("Dragonfly server started.", "mc-version", protocol.CurrentVersion, "go-version", info.GoVersion, "commit", revision)
	srv.startListening()
	go srv.wait()
}

// Accept accepts incoming players into the server, returning an iterator that
// yields players that join the server while blocking otherwise. The iterator
// returned ends when the Server is closed using a call to Close. The loop body
// runs on the player's world owner: blocking there stalls that world, and
// calling world.Call, world.CallEntity, world.CallRef, or Task.Wait for the
// same owner deadlocks. Players returned are only valid within the block of the
// for loop used to iterate over them. Use p.H() with player.Do for work that
// outlives the loop body:
//
//	for p := range srv.Accept() {
//	  // p is valid here
//	  go func() {
//	    // p is no longer valid here
//	  }()
//	}
//	// p is no longer valid here
func (srv *Server) Accept() iter.Seq[*player.Player] {
	return func(yield func(*player.Player) bool) {
		for {
			inc, ok := <-srv.incoming
			if !ok {
				return
			}
			if srv.acceptIncoming(inc, yield) {
				return
			}
		}
	}
}

// acceptIncoming spawns a single pending player into its world or aborts it,
// releasing its admission WaitGroup token before invoking yield or returning.
func (srv *Server) acceptIncoming(inc incoming, yield func(*player.Player) bool) (stop bool) {
	admitted := sync.OnceFunc(srv.admWg.Done)
	defer admitted()

	if srv.isClosed() {
		srv.abortPending(inc, chat.MessageServerDisconnect.Resolve(inc.conf.Locale))
		return false
	}

	ret, err := world.Call(context.Background(), inc.w, func(tx *world.Tx) (bool, error) {
		// The player must be online before it is added: a world.Handler may
		// disconnect it right away, which saves its data.
		srv.publish(inc.p)

		panicked := true
		defer func() {
			if !panicked {
				return
			}
			// A handler panicked while the player was spawning.
			if e, ok := inc.p.handle.Entity(tx); ok {
				inc.p.s.Close(tx, e.(*player.Player))
			}
		}()
		inc.p.s.SetHandle(inc.p.handle, inc.conf.Skin)
		p := tx.AddEntity(inc.p.handle).(*player.Player)
		spawned := inc.p.s.Spawn(p, tx)
		panicked = false
		admitted()

		if !spawned {
			return false, nil
		}
		return !yield(p), nil
	})
	if err != nil {
		srv.abortPending(inc, "join failed")
		return false
	}
	return ret
}

// publish moves a player from pending to p.
func (srv *Server) publish(p *onlinePlayer) {
	srv.pmu.Lock()
	defer srv.pmu.Unlock()
	delete(srv.pending, p.handle.UUID())
	srv.p[p.handle.UUID()] = p
	srv.pwg.Add(1)
}

// release allows the player with the UUID passed to log in again.
func (srv *Server) release(id uuid.UUID) {
	srv.pmu.Lock()
	defer srv.pmu.Unlock()
	delete(srv.pending, id)
}

// isClosed reports whether server shutdown has started.
func (srv *Server) isClosed() bool {
	srv.pmu.RLock()
	closed := srv.closed
	srv.pmu.RUnlock()
	return closed
}

// abortPending cleans up a pending player that never spawned into a world.
func (srv *Server) abortPending(inc incoming, reason string) {
	defer srv.release(inc.p.handle.UUID())
	// Join failed before spawn: the entity was never added, so close the
	// orphaned handle and fully tear the session down (Disconnect only writes a
	// packet; CloseConnection frees the conn/goroutines).
	_ = inc.p.handle.Close()
	inc.p.s.Disconnect(reason)
	inc.p.s.CloseConnection()
}

// World returns the overworld of the server. Players will be spawned in this
// world and this world will be read from and written to when the world is
// edited.
func (srv *Server) World() *world.World {
	return srv.world
}

// Nether returns the nether world of the server. Players are transported to it
// when entering a nether portal in the world returned by the World method.
func (srv *Server) Nether() *world.World {
	return srv.nether
}

// End returns the end world of the server. Players are transported to it when
// entering an end portal in the world returned by the World method.
func (srv *Server) End() *world.World {
	return srv.end
}

// Chat returns the chat of the server. Players joining the server subscribe to
// this chat and write their chat messages to it.
func (srv *Server) Chat() *chat.Chat {
	return srv.conf.Chat
}

// MaxPlayerCount returns the maximum amount of players that are allowed to
// play on the server at the same time. Players trying to join when the server
// is full will be refused to enter. If the config has a maximum player count
// set to 0, MaxPlayerCount will return Server.PlayerCount + 1.
func (srv *Server) MaxPlayerCount() int {
	if srv.conf.MaxPlayers == 0 {
		srv.pmu.RLock()
		defer srv.pmu.RUnlock()
		return len(srv.p) + 1
	}
	return srv.conf.MaxPlayers
}

// PlayerCount returns the total number of players connected to the Server.
func (srv *Server) PlayerCount() int {
	srv.pmu.RLock()
	defer srv.pmu.RUnlock()
	return len(srv.p)
}

// Players returns an iterator that yields players currently online. If Players
// is called from within a transaction, the respective transaction should be
// passed. Passing nil is otherwise valid. Each loop body runs on the yielded
// player's world owner, so blocking stalls that world and calling world.Call,
// world.CallEntity, world.CallRef, or Task.Wait for the same owner deadlocks.
// Players in other worlds are yielded by blocking on those owners sequentially;
// mirrored handlers in two worlds can therefore deadlock each other. For
// fan-out, collect Player.H values and schedule each with player.Do instead.
// Players returned are only valid within the block of the for loop used to
// iterate over them:
//
//	for p := range srv.Players(nil) {
//	  // p is valid here
//	  go func() {
//	    // p is no longer valid here
//	  }()
//	}
//	// p is no longer valid here
//
// Collecting all values from the iterator using a function such as
// slices.Collect immediately invalidates the players because their transactions
// will be finished. Use Player.H(), player.NewRef, or player.Do when a
// player must be referenced after the iterator callback returns.
func (srv *Server) Players(tx *world.Tx) iter.Seq[*player.Player] {
	srv.pmu.RLock()
	handles := make([]*world.EntityHandle, 0, len(srv.p))
	for _, p := range srv.p {
		handles = append(handles, p.handle)
	}
	srv.pmu.RUnlock()

	return func(yield func(*player.Player) bool) {
		for _, handle := range handles {
			if tx != nil {
				if e, ok := handle.Entity(tx); ok {
					if !yield(e.(*player.Player)) {
						break
					}
					continue
				}
			}
			ret, err := player.Call(context.Background(), handle, func(_ *world.Tx, p *player.Player) (bool, error) {
				return !yield(p), nil
			})
			if err != nil {
				continue
			}
			if ret {
				break
			}
		}
	}
}

// Player looks for a player on the server with the UUID passed. If found, the
// entity handle is returned and the bool returns holds a true value. If not,
// the bool returned is false and the handle is nil.
func (srv *Server) Player(uuid uuid.UUID) (*world.EntityHandle, bool) {
	srv.pmu.RLock()
	defer srv.pmu.RUnlock()
	p, ok := srv.p[uuid]
	if !ok {
		return nil, false
	}
	return p.handle, ok
}

// PlayerByName looks for a player on the server with the name passed. If
// found, the entity handle is returned and the bool returned holds a true
// value. If not, the bool is false and the handle is nil
func (srv *Server) PlayerByName(name string) (*world.EntityHandle, bool) {
	srv.pmu.RLock()
	players := slices.Collect(maps.Values(srv.p))
	srv.pmu.RUnlock()
	if p, ok := sliceutil.SearchValue(players, func(p *onlinePlayer) bool {
		return p.name == name
	}); ok {
		return p.handle, true
	}
	return nil, false
}

// PlayerByXUID looks for a player on the server with the XUID passed. If
// found, the entity handle is returned and the bool returned is true. If no
// player with the XUID was found, nil and false are returned.
func (srv *Server) PlayerByXUID(xuid string) (*world.EntityHandle, bool) {
	srv.pmu.RLock()
	players := slices.Collect(maps.Values(srv.p))
	srv.pmu.RUnlock()
	if p, ok := sliceutil.SearchValue(players, func(p *onlinePlayer) bool {
		return p.xuid == xuid
	}); ok {
		return p.handle, true
	}
	return nil, false
}

// CloseOnProgramEnd closes the server right before the program ends, so that
// all data of the server are saved properly.
func (srv *Server) CloseOnProgramEnd() {
	c := make(chan os.Signal, 2)
	signal.Notify(c, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-c
		if err := srv.Close(); err != nil {
			srv.conf.Log.Error("close server: " + err.Error())
		}
	}()
}

// Close closes the server, making any call to Run/Accept cancel immediately.
func (srv *Server) Close() error {
	if srv.started.Load() == nil {
		panic("server not yet running")
	}
	srv.once.Do(srv.close)
	return nil
}

// close stops the server, storing player and world data to disk.
func (srv *Server) close() {
	srv.conf.Log.Info("Server closing...")

	// Stop admitting new connections and drain in-flight admissions before
	// snapshotting players, waiting on pwg, or closing providers and worlds.
	srv.pmu.Lock()
	srv.closed = true
	close(srv.closing)
	srv.pmu.Unlock()
	srv.admWg.Wait()

	srv.conf.Log.Debug("Disconnecting players...")
	srv.pmu.RLock()
	players := slices.Collect(maps.Values(srv.p))
	srv.pmu.RUnlock()
	for _, online := range players {
		if _, err := player.Call(context.Background(), online.handle, func(_ *world.Tx, p *player.Player) (struct{}, error) {
			p.Disconnect(chat.MessageServerDisconnect.Resolve(p.Locale()))
			return struct{}{}, nil
		}); err != nil {
			if errors.Is(err, world.ErrWorldClosed) {
				online.s.Disconnect(chat.MessageServerDisconnect.Resolve(language.English))
			}
			// The player's world closed without closing the player. Its session
			// stops without a world once the connection is closed.
			online.s.CloseConnection()
		}
	}
	srv.pwg.Wait()

	srv.conf.Log.Debug("Closing player provider...")
	if err := srv.conf.PlayerProvider.Close(); err != nil {
		srv.conf.Log.Error("Close player provider: " + err.Error())
	}

	srv.conf.Log.Debug("Closing worlds...")
	for _, w := range []*world.World{srv.end, srv.nether, srv.world} {
		if err := w.Close(); err != nil {
			srv.conf.Log.Error(fmt.Sprintf("Close dimension %v: ", w.Dimension()) + err.Error())
		}
	}

	// Connections must be closed before their listener, so that clients still
	// receive the disconnect message.
	srv.connWg.Wait()

	srv.conf.Log.Debug("Closing listeners...")
	for _, l := range srv.listeners {
		if err := l.Close(); err != nil {
			srv.conf.Log.Error("Close listener: " + err.Error())
		}
	}
	srv.wg.Wait()
}

// listen makes the Server listen for new connections from the Listener passed.
// This may be used to listen for players on different interfaces. Note that
// the maximum player count of additional Listeners added is not enforced
// automatically. The limit must be enforced by the Listener.
func (srv *Server) listen(l Listener) {
	wg := new(sync.WaitGroup)
	ctx, cancel := context.WithCancel(context.Background())
	for {
		c, err := l.Accept()
		if err != nil {
			// Cancel the context so that any call to StartGameContext is
			// cancelled rapidly.
			cancel()
			// First wait until all connections that are being handled are done
			// inserting the player into the channel. Afterwards, when we're
			// sure no more values will be inserted in the players channel, we
			// can return so the player channel can be closed.
			wg.Wait()
			srv.wg.Done()
			return
		}

		wg.Add(1)
		go func() {
			defer wg.Done()

			srv.finaliseConn(ctx, c, l)
		}()
	}
}

// startListening starts making the EncodeBlock listener listen, accepting new
// connections from players.
func (srv *Server) startListening() {
	srv.makeBlockEntries()
	srv.makeItemComponents()
	srv.makeDimensionData()

	for _, l := range srv.listeners {
		go srv.listen(l)
	}
}

// makeBlockEntries initialises the server's block components map using the
// registered custom blocks. It allows block components to be created only once
// at startup.
func (srv *Server) makeBlockEntries() {
	custom, dataDriven := slices.Collect(maps.Values(srv.conf.Blocks.CustomBlocks())), world.DataDrivenBlocks()
	srv.customBlocks = make([]protocol.BlockEntry, 0, len(dataDriven)+len(custom))
	for _, b := range dataDriven {
		srv.customBlocks = append(srv.customBlocks, protocol.BlockEntry{Name: b.Name, Properties: b.Components})
	}

	for i, b := range custom {
		name, _ := b.EncodeBlock()
		srv.customBlocks = append(srv.customBlocks, protocol.BlockEntry{
			Name:       name,
			Properties: blockinternal.Components(name, b, 10000+int32(i)),
		})
	}
}

// makeItemComponents initialises the server's item components map using the
// registered custom items. It allows item components to be created only once
// at startup
func (srv *Server) makeItemComponents() {
	custom := world.CustomItems()
	srv.customItems = make([]protocol.ItemEntry, len(custom))

	for i, it := range custom {
		name, _ := it.EncodeItem()
		rid, _, _ := world.ItemRuntimeID(it)
		_, isCustomBlock := it.(world.CustomBlock)
		var entryVersion int32 = protocol.ItemEntryVersionDataDriven
		if isCustomBlock {
			entryVersion = protocol.ItemEntryVersionNone
		}
		srv.customItems[i] = protocol.ItemEntry{
			Name:           name,
			ComponentBased: !isCustomBlock,
			RuntimeID:      int16(rid),
			Version:        entryVersion,
			Data:           iteminternal.Components(it),
		}
	}
}

// makeDimensionData initialises the server's custom dimensions list.
func (srv *Server) makeDimensionData() {
	dimensions := world.CustomDimensions()
	srv.customDimensions = make([]protocol.DimensionDefinition, 0, len(dimensions))
	for _, registration := range dimensions {
		r := registration.Dimension.Range()
		srv.customDimensions = append(srv.customDimensions, protocol.DimensionDefinition{
			Name:          registration.Name,
			MinimumY:      int32(r.Min()),
			HeightRange:   int32(r.Max() - r.Min()),
			Generator:     protocol.GeneratorVoid,
			DimensionType: int32(registration.ID),
		})
	}
}

// wait awaits the closing of all Listeners added to the Server through a call
// to listen and closed the players channel once that happens.
func (srv *Server) wait() {
	srv.wg.Wait()
	srv.conf.Log.Info("Server closed.", "uptime", time.Since(*srv.started.Load()).String())
	close(srv.incoming)
}

// finaliseConn finalises the session.Conn passed and adds it to the incoming
// channel.
func (srv *Server) finaliseConn(ctx context.Context, conn session.Conn, l Listener) {
	id := uuid.MustParse(conn.IdentityData().Identity)
	if reason, ok := srv.reserve(id); !ok {
		_ = l.Disconnect(conn, reason)
		srv.conf.Log.Debug("spawn failed: "+reason, "raddr", conn.RemoteAddr())
		return
	}

	handedOff := false
	defer func() {
		if !handedOff {
			srv.release(id)
			srv.admWg.Done()
		}
	}()

	data := srv.defaultGameData()

	d, w, err := srv.conf.PlayerProvider.Load(id, srv.dimension)
	if err != nil {
		w = srv.world
		d.Position = w.Spawn().Vec3Centre()
		d.GameMode = w.DefaultGameMode()
	}

	data.PlayerPosition = vec64To32(d.Position).Add(mgl32.Vec3{0, 1.62})
	dim, _ := world.DimensionID(w.Dimension())
	data.Dimension = int32(dim)
	data.Yaw, data.Pitch = float32(d.Rotation.Yaw()), float32(d.Rotation.Pitch())

	data.EmoteChatMuted = srv.conf.MuteEmoteChat

	err = srv.startGame(ctx, conn, data)
	if srv.isClosed() {
		// Closing also cancels startGame, so this must be checked before err.
		_ = l.Disconnect(conn, chat.MessageServerDisconnect.Resolve(language.English))
		return
	}
	if err != nil {
		_ = l.Disconnect(conn, "Connection timeout.")

		srv.conf.Log.Debug("spawn failed: "+err.Error(), "raddr", conn.RemoteAddr())
		return
	}

	_ = conn.WritePacket(&packet.ItemRegistry{Items: srv.customItems})
	inc := srv.createPlayer(id, conn, d, w)
	select {
	case srv.incoming <- inc:
		handedOff = true
	case <-srv.closing:
		srv.abortPending(inc, chat.MessageServerDisconnect.Resolve(inc.conf.Locale))
	}
}

// reserve starts the admission of the player with the UUID passed. If it may
// not join, false is returned with the reason.
func (srv *Server) reserve(id uuid.UUID) (reason string, ok bool) {
	srv.pmu.Lock()
	defer srv.pmu.Unlock()
	if srv.closed {
		return chat.MessageServerDisconnect.Resolve(language.English), false
	}
	_, online := srv.p[id]
	_, pending := srv.pending[id]
	if online || pending {
		return "Already logged in.", false
	}
	srv.pending[id] = struct{}{}
	srv.admWg.Add(1)
	return "", true
}

// startGameTimeout is how long a client may take to spawn after it logged in.
const startGameTimeout = time.Minute

// startGame spawns the client of conn, giving up if it takes too long or if the
// Server closes.
func (srv *Server) startGame(ctx context.Context, conn session.Conn, data minecraft.GameData) error {
	ctx, cancel := context.WithTimeout(ctx, startGameTimeout)
	defer cancel()
	go func() {
		select {
		case <-srv.closing:
			cancel()
		case <-ctx.Done():
		}
	}()
	return conn.StartGameContext(ctx, data)
}

// defaultGameData returns a minecraft.GameData as sent for a new player. It
// may later be modified if the player was saved in the player provider of the
// server.
func (srv *Server) defaultGameData() minecraft.GameData {
	gm, _ := world.GameModeID(srv.world.DefaultGameMode())
	if srv.world.DefaultGameMode() == world.GameModeSpectator {
		gm = packet.GameTypeSpectator
	}
	return minecraft.GameData{
		// Entity runtime/unique ID for the player itself is always 1 in df.
		EntityUniqueID:  1,
		EntityRuntimeID: 1,

		WorldName:       srv.conf.Name,
		BaseGameVersion: protocol.CurrentVersion,

		Time:       int64(srv.world.Time()),
		Difficulty: 2,

		PlayerGameMode:    int32(gm),
		PlayerPermissions: packet.PermissionLevelMember,
		PlayerPosition:    vec64To32(srv.world.Spawn().Vec3Centre().Add(mgl64.Vec3{0, 1.62})),

		Items:        srv.itemEntries(),
		CustomBlocks: srv.customBlocks,
		GameRules: []protocol.GameRule{
			{Name: "naturalregeneration", Value: false},
			{Name: "locatorBar", Value: false},
		},

		ServerAuthoritativeInventory: true,
		PlayerMovementSettings: protocol.PlayerMovementSettings{
			ServerAuthoritativeBlockBreaking: true,
		},
		Dimensions:  srv.customDimensions,
		VoxelShapes: world.VoxelShapes(),
	}
}

// dimension returns a world by a dimension passed.
func (srv *Server) dimension(dimension world.Dimension) *world.World {
	switch dimension {
	default:
		return srv.world
	case world.Nether:
		return srv.nether
	case world.End:
		return srv.end
	}
}

// handleSessionClose handles the closing of a session. It removes the player
// of the session from the server and saves its data. The player cannot log in
// again until handleSessionClosed is called.
func (srv *Server) handleSessionClose(tx *world.Tx, c session.Controllable) {
	id := c.UUID()
	srv.pmu.Lock()
	delete(srv.p, id)
	srv.pending[id] = struct{}{}
	srv.pmu.Unlock()

	if tx == nil {
		srv.conf.Log.Error("Save player data: player's worlds closed before teardown; data not saved", "uuid", id)
		return
	}
	if err := srv.conf.PlayerProvider.Save(id, c.(*player.Player).Data(), tx.World()); err != nil {
		srv.conf.Log.Error("Save player data: " + err.Error())
	}
}

// handleSessionClosed allows the player of a session that finished closing to
// log in again. Until then, the session still removes that player's UUID from
// the player list and chat, which would affect a new session of the player.
func (srv *Server) handleSessionClosed(c session.Controllable) {
	srv.release(c.UUID())
	srv.pwg.Done()
}

// createPlayer creates a new player instance using the UUID and connection
// passed without registering it on the server or session list yet.
func (srv *Server) createPlayer(id uuid.UUID, conn session.Conn, conf player.Config, w *world.World) incoming {
	srv.connWg.Add(1)
	s := session.Config{
		Log:            srv.conf.Log,
		MaxChunkRadius: srv.conf.MaxChunkRadius,
		EmoteChatMuted: srv.conf.MuteEmoteChat,
		JoinMessage:    srv.conf.JoinMessage,
		QuitMessage:    srv.conf.QuitMessage,
		Chat:           srv.conf.Chat,
		List:           srv.sessions,
		HandleStop:     srv.handleSessionClose,
		HandleClosed:   srv.handleSessionClosed,
		BlockRegistry:  w.BlockRegistry(),
	}.New(trackedConn{Conn: conn, wg: &srv.connWg})

	conf.Name = conn.IdentityData().DisplayName
	conf.XUID = conn.IdentityData().XUID
	conf.UUID = id
	conf.Locale, _ = language.Parse(strings.Replace(conn.ClientData().LanguageCode, "_", "-", 1))
	conf.Skin = srv.parseSkin(conn.ClientData())
	conf.Session = s

	handle := world.EntitySpawnOpts{Position: conf.Position, ID: id}.New(player.Type, conf)
	return incoming{w: w, conf: conf, p: &onlinePlayer{name: conf.Name, xuid: conf.XUID, handle: handle, s: s}}
}

// createWorld loads a world with a specific dimension using the provider set
// in the Config. The nether and end dimensions point to the worlds that players
// are moved to when passing through the respective portals.
func (srv *Server) createWorld(dim world.Dimension, nether, end **world.World) *world.World {
	logger := srv.conf.Log.With("dimension", strings.ToLower(fmt.Sprint(dim)))
	logger.Debug("Loading dimension...")

	conf := world.Config{
		Log:                 logger,
		Dim:                 dim,
		Provider:            srv.conf.WorldProvider,
		Generator:           srv.conf.Generator(dim),
		RandomTickSpeed:     srv.conf.RandomTickSpeed,
		ReadOnly:            srv.conf.ReadOnlyWorld,
		SaveInterval:        srv.conf.SaveInterval,
		ChunkUnloadInterval: srv.conf.ChunkUnloadInterval,
		ChunkLoadWorkers:    srv.conf.ChunkLoadWorkers,
		Entities:            srv.conf.Entities,
		Blocks:              srv.conf.Blocks,
		PortalDestination: func(dim world.Dimension) *world.World {
			switch dim {
			case world.Nether:
				return *nether
			case world.End:
				return *end
			default:
				return nil
			}
		},
	}
	w := conf.New()
	logger.Info("Opened dimension.", "name", w.Name())
	return w
}

// parseSkin parses a skin from the login.ClientData and returns it.
func (srv *Server) parseSkin(data login.ClientData) skin.Skin {
	// Gophertunnel guarantees the following values are valid data and are of
	// the correct size.
	skinResourcePatch, _ := base64.StdEncoding.DecodeString(data.SkinResourcePatch)

	playerSkin := skin.New(data.SkinImageWidth, data.SkinImageHeight)
	playerSkin.Persona = data.PersonaSkin
	playerSkin.Pix, _ = base64.StdEncoding.DecodeString(data.SkinData)
	playerSkin.Model, _ = base64.StdEncoding.DecodeString(data.SkinGeometry)
	playerSkin.ModelConfig, _ = skin.DecodeModelConfig(skinResourcePatch)
	playerSkin.FullID = data.SkinID

	playerSkin.Cape = skin.NewCape(data.CapeImageWidth, data.CapeImageHeight)
	playerSkin.Cape.Pix, _ = base64.StdEncoding.DecodeString(data.CapeData)

	for _, animation := range data.AnimatedImageData {
		var t skin.AnimationType
		switch animation.Type {
		case protocol.SkinAnimationHead:
			t = skin.AnimationHead
		case protocol.SkinAnimationBody32x32:
			t = skin.AnimationBody32x32
		case protocol.SkinAnimationBody128x128:
			t = skin.AnimationBody128x128
		}

		anim := skin.NewAnimation(animation.ImageWidth, animation.ImageHeight, animation.AnimationExpression, t)
		anim.FrameCount = int(animation.Frames)
		anim.Pix, _ = base64.StdEncoding.DecodeString(animation.Image)

		playerSkin.Animations = append(playerSkin.Animations, anim)
	}

	return playerSkin
}

// vec64To32 converts a mgl64.Vec3 to a mgl32.Vec3.
func vec64To32(vec3 mgl64.Vec3) mgl32.Vec3 {
	return mgl32.Vec3{float32(vec3[0]), float32(vec3[1]), float32(vec3[2])}
}

// itemEntries loads a list of all custom item entries of the server, ready to
// be sent in the StartGame packet.
func (srv *Server) itemEntries() []protocol.ItemEntry {
	entries := make([]protocol.ItemEntry, 0, len(vanillaItems))

	for name, e := range vanillaItems {
		entries = append(entries, protocol.ItemEntry{
			Name:           name,
			RuntimeID:      int16(e.RuntimeID),
			ComponentBased: e.ComponentBased,
			Version:        e.Version,
			Data:           e.Data,
		})
	}
	entries = append(entries, srv.customItems...)
	return entries
}

var (
	//go:embed world/vanilla_items.nbt
	vanillaItemsData []byte
	vanillaItems     = map[string]struct {
		RuntimeID      int32          `nbt:"runtime_id"`
		ComponentBased bool           `nbt:"component_based"`
		Version        int32          `nbt:"version"`
		Data           map[string]any `nbt:"data,omitempty"`
	}{}
)

// init reads all item entries from the resource JSON, and sets the according
// values in the runtime ID maps.
func init() {
	_ = nbt.Unmarshal(vanillaItemsData, &vanillaItems)
}
