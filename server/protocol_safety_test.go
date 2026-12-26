package server_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"log/slog"
	"math"
	"math/bits"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/df-mc/dragonfly/server"
	"github.com/df-mc/dragonfly/server/block"
	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/entity"
	"github.com/df-mc/dragonfly/server/item"
	"github.com/df-mc/dragonfly/server/item/category"
	"github.com/df-mc/dragonfly/server/item/recipe"
	"github.com/df-mc/dragonfly/server/player"
	"github.com/df-mc/dragonfly/server/session"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/go-gl/mathgl/mgl32"
	"github.com/go-gl/mathgl/mgl64"
	"github.com/google/uuid"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// timeout is the time after which a server that does not respond is considered to hang.
const timeout = 10 * time.Second

// testServer is a running server.Server that accepts in-memory clients.
type testServer struct {
	*server.Server
	l      *testListener
	joined chan *world.EntityHandle
	log    *errorLog
}

// newTestServer starts a testServer that is closed at the end of the test. The player.Provider may be nil.
func newTestServer(t *testing.T, provider player.Provider) *testServer {
	log := &errorLog{}
	l := &testListener{conns: make(chan session.Conn), closed: make(chan struct{})}
	srv := &testServer{l: l, log: log, joined: make(chan *world.EntityHandle), Server: server.Config{
		Log:                     slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelError})),
		Listeners:               []func(server.Config) (server.Listener, error){func(server.Config) (server.Listener, error) { return l, nil }},
		PlayerProvider:          provider,
		DisableResourceBuilding: true,
	}.New()}
	srv.Listen()
	go func() {
		for p := range srv.Accept() {
			srv.joined <- p.H()
		}
	}()
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

// connect opens a connection with the login data passed, without waiting for its player to join.
func (srv *testServer) connect(data login.ClientData) *testClient {
	c := &testClient{
		id:     login.IdentityData{Identity: uuid.NewString(), DisplayName: "Client"},
		data:   data,
		in:     make(chan packet.Packet),
		closed: make(chan struct{}),
	}
	srv.l.conns <- c
	return c
}

// join connects a client with a valid skin and waits for its player to spawn.
func (srv *testServer) join(t *testing.T) *testClient {
	t.Helper()
	c := srv.connect(clientData(128, 128))
	select {
	case c.h = <-srv.joined:
		return c
	case <-c.closed:
		t.Fatal("client with a valid skin was refused")
	case <-time.After(timeout):
		t.Fatal("client did not join")
	}
	return nil
}

// testListener is a server.Listener for in-memory clients.
type testListener struct {
	conns  chan session.Conn
	closed chan struct{}
	once   sync.Once
}

func (l *testListener) Accept() (session.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *testListener) Disconnect(c session.Conn, _ string) error { return c.Close() }

func (l *testListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

// testClient is an in-memory session.Conn.
type testClient struct {
	id     login.IdentityData
	data   login.ClientData
	h      *world.EntityHandle
	in     chan packet.Packet
	closed chan struct{}
	once   sync.Once

	mu        sync.Mutex
	responses []protocol.ItemStackResponse
	slots     map[uint32]protocol.ItemInstance
}

func (c *testClient) IdentityData() login.IdentityData                           { return c.id }
func (c *testClient) ClientData() login.ClientData                               { return c.data }
func (c *testClient) ClientCacheEnabled() bool                                   { return false }
func (c *testClient) ChunkRadius() int                                           { return 1 }
func (c *testClient) Latency() time.Duration                                     { return 0 }
func (c *testClient) Flush() error                                               { return nil }
func (c *testClient) RemoteAddr() net.Addr                                       { return &net.UDPAddr{} }
func (c *testClient) StartGameContext(context.Context, minecraft.GameData) error { return nil }
func (c *testClient) Close() error                                               { c.once.Do(func() { close(c.closed) }); return nil }

func (c *testClient) ReadPacket() (packet.Packet, error) {
	select {
	case pk := <-c.in:
		if pk == nil {
			panic("read packet")
		}
		return pk, nil
	case <-c.closed:
		return nil, net.ErrClosed
	}
}

func (c *testClient) WritePacket(pk packet.Packet) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch pk := pk.(type) {
	case *packet.ItemStackResponse:
		c.responses = append(c.responses, pk.Responses...)
	case *packet.InventorySlot:
		if pk.WindowID == protocol.WindowIDInventory {
			if c.slots == nil {
				c.slots = map[uint32]protocol.ItemInstance{}
			}
			c.slots[pk.Slot] = pk.NewItem
		}
	}
	return nil
}

// send sends packets to the server in their wire encoding, so that anything gophertunnel would reject fails the test. It
// returns once the server has handled all of them, or false if that made it close the connection.
func (c *testClient) send(t *testing.T, packets ...packet.Packet) bool {
	t.Helper()
	// The server only reads this last packet, which it ignores, after handling those before it.
	for _, pk := range append(packets, &packet.Animate{}) {
		buf := new(bytes.Buffer)
		pk.Marshal(protocol.NewWriter(buf, 0))
		decoded := packet.NewClientPool()[pk.ID()]()
		decoded.Marshal(protocol.NewReader(buf, 0, true))
		select {
		case c.in <- decoded:
		case <-c.closed:
			return false
		case <-time.After(timeout):
			t.Fatalf("server hangs: could not send %T", pk)
		}
	}
	return true
}

// do runs f with the player of the client.
func (c *testClient) do(t *testing.T, f func(tx *world.Tx, p *player.Player)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := player.Do(c.h, f).Wait(ctx); err != nil {
		t.Fatalf("run with player: %v", err)
	}
}

// clickBlock returns the packet a client sends when it uses or breaks the block at pos.
func clickBlock(action uint32, pos cube.Pos, face int32) packet.Packet {
	return &packet.InventoryTransaction{TransactionData: &protocol.UseItemTransactionData{
		ActionType:    action,
		BlockPosition: protocol.BlockPos{int32(pos[0]), int32(pos[1]), int32(pos[2])},
		BlockFace:     face,
	}}
}

// errorLog collects the errors logged by a server.
type errorLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *errorLog) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(b)
}

func (l *errorLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// requireNoPanic fails the test if a session panicked.
func (l *errorLog) requireNoPanic(t *testing.T) {
	t.Helper()
	if s := l.String(); strings.Contains(s, "panicked") {
		t.Fatalf("session panicked: %v", s)
	}
}

// clientData returns valid login data with an HD skin of w by h pixels, a cape and a 16 frame animation.
func clientData(w, h int) login.ClientData {
	pixels := func(w, h int) string { return base64.StdEncoding.EncodeToString(make([]byte, w*h*4)) }
	return login.ClientData{
		SkinID: "skin", SkinImageWidth: w, SkinImageHeight: h, SkinData: pixels(w, h),
		CapeImageWidth: 64, CapeImageHeight: 32, CapeData: pixels(64, 32),
		AnimatedImageData: []login.SkinAnimation{{
			Type: protocol.SkinAnimationBody128x128, Frames: 16, ImageWidth: 128, ImageHeight: 128 * 16, Image: pixels(128, 128*16),
		}},
	}
}

// panicHandler panics when its player uses an item and again when it quits.
type panicHandler struct{ player.NopHandler }

func (panicHandler) HandleItemUse(*player.Context) { panic("item use") }
func (panicHandler) HandleQuit(*player.Player)     { panic("quit") }

// kickHandler disconnects its player when it uses an item.
type kickHandler struct{ player.NopHandler }

func (kickHandler) HandleItemUse(ctx *player.Context) { ctx.Player().Disconnect("kicked") }

// panicProvider is a player.Provider that panics when saving a player.
type panicProvider struct{ player.NopProvider }

func (panicProvider) Save(uuid.UUID, player.Config, *world.World) error { panic("save") }

// TestPanicOnlyClosesSession guards against a panic while handling a packet or closing the session terminating the
// process, or leaving anything of the player behind.
func TestPanicOnlyClosesSession(t *testing.T) {
	useItem := clickBlock(protocol.UseItemActionClickAir, cube.Pos{}, 255)
	for _, test := range []struct {
		name     string
		provider player.Provider
		handler  player.Handler
		pk       packet.Packet
		logs     []string
	}{
		{"packet handler and quit", nil, panicHandler{}, useItem, []string{"handle *packet.InventoryTransaction", "close controllable", "panicHandler.HandleItemUse"}},
		{"kick and save", panicProvider{}, kickHandler{}, useItem, []string{"handle *packet.InventoryTransaction", "panicProvider.Save"}},
		{"read packet", nil, player.NopHandler{}, nil, []string{"read packet"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv := newTestServer(t, test.provider)
			other, c := srv.join(t), srv.join(t)
			c.do(t, func(_ *world.Tx, p *player.Player) { p.Handle(test.handler) })

			if test.pk != nil {
				c.send(t, test.pk)
			} else {
				c.in <- nil
			}
			select {
			case <-c.closed:
			case <-time.After(timeout):
				t.Fatal("connection was not closed after a panic")
			}
			other.do(t, func(tx *world.Tx, _ *player.Player) {
				if n := len(slices.Collect(tx.Players())); n != 1 || srv.PlayerCount() != 1 {
					t.Errorf("players in world = %v, on server = %v, want 1", n, srv.PlayerCount())
				}
			})
			if !other.send(t) {
				t.Error("session of another player was closed")
			}
			for _, want := range test.logs {
				if !strings.Contains(srv.log.String(), want) {
					t.Errorf("log does not contain %q: %v", want, srv.log.String())
				}
			}
			if test.provider != nil {
				// Server.Close would panic while saving the other player.
				other.do(t, func(_ *world.Tx, p *player.Player) { p.Handle(kickHandler{}) })
				other.send(t, test.pk)
			}
		})
	}
}

// TestInvalidSkinDimensionsRejected guards against dimensions that overflow the size checks of gophertunnel.
func TestInvalidSkinDimensionsRejected(t *testing.T) {
	srv := newTestServer(t, nil)

	const loginSide = 1 << (bits.UintSize/2 - 1) // loginSide * loginSide * 4 overflows to 0 as an int.
	logins := map[string]func(d *login.ClientData){
		"skin":                func(d *login.ClientData) { d.SkinImageWidth, d.SkinImageHeight, d.SkinData = loginSide, loginSide, "" },
		"cape":                func(d *login.ClientData) { d.CapeImageWidth, d.CapeImageHeight = -64, -32 },
		"cape without height": func(d *login.ClientData) { d.CapeImageHeight, d.CapeData = 0, "" },
		"animation": func(d *login.ClientData) {
			d.AnimatedImageData[0].ImageWidth, d.AnimatedImageData[0].ImageHeight, d.AnimatedImageData[0].Image = loginSide, loginSide, ""
		},
	}
	for name, mutate := range logins {
		t.Run("login "+name, func(t *testing.T) {
			data := clientData(64, 64)
			mutate(&data)
			select {
			case <-srv.connect(data).closed:
			case <-srv.joined:
				t.Fatal("client was able to join")
			case <-time.After(timeout):
				t.Fatal("client was not disconnected")
			}
		})
	}

	const side = 1 << 16 // side * side * 4 overflows to 0 as a uint32.
	packets := map[string]func(s *protocol.Skin){
		"skin": func(s *protocol.Skin) { s.SkinImageWidth, s.SkinImageHeight = side, side },
		"cape": func(s *protocol.Skin) { s.CapeImageWidth, s.CapeImageHeight = side, side },
		"animation": func(s *protocol.Skin) {
			s.Animations = []protocol.SkinAnimation{{AnimationType: protocol.SkinAnimationHead, ImageWidth: side, ImageHeight: side}}
		},
	}
	for name, mutate := range packets {
		t.Run("packet "+name, func(t *testing.T) {
			sk := protocol.Skin{SkinID: "skin", SkinGeometry: []byte("{}"), SkinResourcePatch: []byte("{}")}
			if !srv.join(t).send(t, &packet.PlayerSkin{Skin: sk}) {
				t.Fatal("valid skin was rejected")
			}
			mutate(&sk)
			if srv.join(t).send(t, &packet.PlayerSkin{Skin: sk}) {
				t.Fatal("invalid skin was accepted")
			}
			srv.log.requireNoPanic(t)
		})
	}
}

// TestMalformedItemNBT guards against item NBT sent by a client panicking while it is decoded.
func TestMalformedItemNBT(t *testing.T) {
	srv := newTestServer(t, nil)
	c := srv.join(t)

	nested := func(it map[string]any) map[string]any { return map[string]any{"Items": []any{it}} }
	explosion := func(data map[string]any) map[string]any {
		return map[string]any{"Fireworks": map[string]any{"Explosions": []any{data}}}
	}
	for _, test := range []struct {
		it  world.Item
		nbt map[string]any
	}{
		{item.Diamond{}, map[string]any{"display": map[string]any{"Lore": []any{map[string]any{}}}}},
		{item.Diamond{}, map[string]any{"dragonflyData": []any{byte(1), byte(2)}}},
		{block.NewChest(), nested(map[string]any{"Name": "minecraft:diamond", "Count": byte(1), "tag": map[string]any{"dragonflyData": []any{byte(1)}}})},
		{block.NewChest(), nested(map[string]any{"Block": map[string]any{"name": "minecraft:stone", "states": map[string]any{"a": int64(1)}}})},
		{block.Bed{}, map[string]any{"color": byte(16)}},
		{block.Banner{}, map[string]any{"Patterns": []any{map[string]any{"Pattern": "unknown"}}}},
		{block.Banner{}, map[string]any{"Patterns": []any{"bo"}}},
		{block.DecoratedPot{}, map[string]any{"sherds": []any{map[string]any{}}}},
		{block.DecoratedPot{}, map[string]any{"sherds": []any{"minecraft:unknown", "minecraft:diamond"}}},
		{block.Beacon{}, map[string]any{"Primary": int32(6), "Secondary": int32(7)}},
		{block.Skull{}, map[string]any{"SkullType": byte(7)}},
		{item.Firework{}, map[string]any{"Fireworks": map[string]any{"Explosions": []any{"explosion"}}}},
		{item.Firework{}, explosion(map[string]any{})},
		{item.Firework{}, explosion(map[string]any{"FireworkType": byte(5), "FireworkColor": []any{}})},
		{item.FireworkStar{}, map[string]any{"FireworksItem": map[string]any{"FireworkColor": []any{"red"}}}},
		{item.WrittenBook{}, map[string]any{"pages": []any{"page"}}},
		{item.WrittenBook{}, map[string]any{"pages": []any{map[string]any{"text": int32(1)}}}},
	} {
		// The client's item is only compared to the actual item if there is one in the slot.
		c.do(t, func(_ *world.Tx, p *player.Player) { _ = p.Inventory().SetItem(0, item.NewStack(test.it, 1)) })

		rid, meta, _ := world.ItemRuntimeID(test.it)
		st := protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: rid, MetadataValue: uint32(meta)}, Count: 1, NBTData: test.nbt}
		if b, ok := test.it.(world.Block); ok {
			st.BlockRuntimeID = int32(world.DefaultBlockRegistry.BlockRuntimeID(b))
		}
		open := c.send(t, &packet.MobEquipment{EntityRuntimeID: 1, NewItem: protocol.ItemInstance{Stack: st}})
		if srv.log.requireNoPanic(t); !open {
			t.Fatalf("session was closed for %T with NBT %v", test.it, test.nbt)
		}
	}
}

func init() { world.RegisterItem(chargedItem{}) }

// chargedItem is a custom item that, like custom items may, encodes a bool but decodes the byte that a client returns.
type chargedItem struct{ charged bool }

func (chargedItem) EncodeItem() (string, int16) { return "test:charged", 0 }
func (chargedItem) Name() string                { return "Charged" }
func (chargedItem) Texture() image.Image        { return image.NewRGBA(image.Rect(0, 0, 16, 16)) }
func (chargedItem) Category() category.Category { return category.Items() }
func (c chargedItem) EncodeNBT() map[string]any { return map[string]any{"charged": c.charged} }
func (chargedItem) DecodeNBT(m map[string]any) any {
	return chargedItem{charged: m["charged"] == byte(1)}
}

// TestDropItemWithValues guards against items with values, which are not read back from the client, being treated as out
// of sync or losing those values.
func TestDropItemWithValues(t *testing.T) {
	c := newTestServer(t, nil).join(t)

	valued := item.NewStack(item.Diamond{}, 1).WithValue("key", "value")
	box := block.NewShulkerBox()
	_ = box.Inventory(nil, cube.Pos{}).SetItem(0, valued)
	for slot, it := range []item.Stack{valued, item.NewStack(box, 1), item.NewStack(chargedItem{charged: true}, 1).WithValue("key", "value")} {
		c.do(t, func(_ *world.Tx, p *player.Player) { _ = p.Inventory().SetItem(slot, it) })
		var held protocol.ItemInstance
		eventually(t, "server did not send the item", func() (ok bool) {
			held, ok = c.slots[uint32(slot)]
			return ok
		}, &c.mu)

		if !c.send(t, &packet.InventoryTransaction{
			TransactionData: &protocol.NormalTransactionData{},
			Actions: []protocol.InventoryAction{
				{SourceType: protocol.InventoryActionSourceWorld, NewItem: held},
				{SourceType: protocol.InventoryActionSourceContainer, WindowID: protocol.Option(int8(protocol.WindowIDInventory)), InventorySlot: uint32(slot), OldItem: held},
			},
		}) {
			t.Fatal("session was closed")
		}
		c.do(t, func(tx *world.Tx, p *player.Player) {
			if left, _ := p.Inventory().Item(slot); !left.Empty() {
				t.Errorf("%v was not dropped", left)
			}
			if slot == 2 {
				// Dropping an item decodes its own encoding, in which chargedItem does not support the bool.
				return
			}
			for e := range tx.Entities() {
				if ent, ok := e.(*entity.Ent); ok && ent.Behaviour().(*entity.ItemBehaviour).Item().Equal(it) {
					return
				}
			}
			t.Errorf("no dropped item is equal to %v with its values", it)
		})
	}
}

// TestSmithingWithEmptySlots guards against empty smithing table slots panicking or being accepted as an ingredient.
func TestSmithingWithEmptySlots(t *testing.T) {
	srv := newTestServer(t, nil)
	// Unlike vanilla recipes, this one has no item tags or variants, so its ingredients are compared as plain stacks.
	diamond := item.NewStack(item.Diamond{}, 1)
	recipe.Register(recipe.NewSmithingTransform(diamond, diamond, diamond, diamond, "smithing_table"))

	c := srv.join(t)
	c.do(t, func(tx *world.Tx, p *player.Player) {
		pos := cube.PosFromVec3(p.Position()).Add(cube.Pos{2})
		tx.SetBlock(pos, block.SmithingTable{}, nil)
		p.OpenBlockContainer(pos, tx)
	})

	for name, index := range map[string]int{
		"transform": slices.IndexFunc(recipe.Recipes(), func(r recipe.Recipe) bool { _, ok := r.(recipe.SmithingTransform); return ok }),
		"trim":      slices.IndexFunc(recipe.Recipes(), func(r recipe.Recipe) bool { _, ok := r.(recipe.SmithingTrim); return ok }),
		"custom":    len(recipe.Recipes()) - 1,
	} {
		if !c.send(t, &packet.ItemStackRequest{Requests: []protocol.ItemStackRequest{{
			RequestID: int32(-1 - 2*index),
			Actions:   []protocol.StackRequestAction{&protocol.CraftRecipeStackRequestAction{RecipeNetworkID: uint32(index) + 1, NumberOfCrafts: 1}},
		}}}) {
			t.Fatalf("%v: session was closed", name)
		}
		eventually(t, name+": craft was not rejected", func() bool {
			return slices.ContainsFunc(c.responses, func(r protocol.ItemStackResponse) bool {
				return r.RequestID == int32(-1-2*index) && r.Status == protocol.ItemStackResponseStatusError
			})
		}, &c.mu)
	}
	srv.log.requireNoPanic(t)
}

// TestExtremeMovement guards against finite but extreme positions causing endless loops and allocations.
func TestExtremeMovement(t *testing.T) {
	c := newTestServer(t, nil).join(t)
	var (
		start mgl64.Vec3
		yaw   float32
	)
	c.do(t, func(_ *world.Tx, p *player.Player) {
		p.SetGameMode(world.GameModeSurvival)
		p.StartSprinting()
		start = p.Position()
	})
	move := func(pos mgl32.Vec3) {
		t.Helper()
		// The rotation always changes, as a pending teleport is not acknowledged by a client that does not move at all.
		yaw += 10
		if !c.send(t, &packet.PlayerAuthInput{Position: pos, Yaw: yaw, HeadYaw: yaw, InputData: protocol.NewInputFlags(packet.InputFlagCount)}) {
			t.Fatalf("session was closed after moving to %v", pos)
		}
	}

	move(mgl32.Vec3{math.MaxFloat32, -math.MaxFloat32, 3.1e7})
	c.do(t, func(_ *world.Tx, p *player.Player) {
		if p.Position().Sub(start).Len() > 0.01 {
			t.Errorf("position = %v, want %v", p.Position(), start)
		}
	})

	move(mgl32.Vec3{2e7, float32(start[1]) + 1.62, 2e7})
	c.do(t, func(_ *world.Tx, p *player.Player) {
		if p.Position()[0] != 2e7 || p.Food() != 0 {
			t.Errorf("position = %v, food = %v, want to be moved and out of food", p.Position(), p.Food())
		}
		p.SetFood(20)
		p.Exhaust(math.Inf(1))
		if p.Food() != 20 {
			t.Errorf("food = %v after infinite exhaustion, want 20", p.Food())
		}
		p.Exhaust(math.MaxFloat64)
		if p.Food() != 0 {
			t.Errorf("food = %v after extreme exhaustion, want 0", p.Food())
		}
	})

	c.do(t, func(_ *world.Tx, p *player.Player) { p.Teleport(start) })
	move(mgl32.Vec3{float32(math.NaN()), float32(math.NaN()), float32(math.NaN())})
	move(mgl32.Vec3{2e7, float32(start[1]) + 1.62, 2e7})
	c.do(t, func(_ *world.Tx, p *player.Player) {
		if p.Position() != start {
			t.Errorf("position = %v, want a teleport to %v not to be acknowledged by NaN", p.Position(), start)
		}
	})
}

// TestBlockFace guards against block faces that do not exist, and those of replaced blocks, being used for placement.
func TestBlockFace(t *testing.T) {
	srv := newTestServer(t, nil)
	place := func(it world.Item, clicked world.Block, face int32) (placed world.Block, open bool) {
		t.Helper()
		c := srv.join(t)
		var pos cube.Pos
		c.do(t, func(tx *world.Tx, p *player.Player) {
			pos = cube.PosFromVec3(p.Position()).Add(cube.Pos{2})
			tx.SetBlock(pos.Side(cube.FaceWest), block.Log{Wood: block.JungleWood()}, nil)
			tx.SetBlock(pos, clicked, nil)
			p.SetHeldItems(item.NewStack(it, 1), item.Stack{})
		})
		open = c.send(t, clickBlock(protocol.UseItemActionClickBlock, pos, face))
		if _, err := world.Call(context.Background(), srv.World(), func(tx *world.Tx) (struct{}, error) {
			placed = tx.Block(pos)
			return struct{}{}, nil
		}); err != nil && !errors.Is(err, world.ErrWorldClosed) {
			t.Fatal(err)
		}
		srv.log.requireNoPanic(t)
		return placed, open
	}

	if _, open := place(block.ItemFrame{}, block.Stone{}, 6); open {
		t.Error("session was not closed after clicking a face that does not exist")
	}
	if b, _ := place(block.ShulkerBox{}, block.ShortGrass{}, int32(cube.FaceEast)); b.(block.ShulkerBox).Facing != cube.FaceUp {
		t.Errorf("shulker box that replaced a block = %v, want it to face up", b)
	}
	if b, _ := place(block.CocoaBean{}, block.ShortGrass{}, int32(cube.FaceEast)); b != (block.ShortGrass{}) {
		t.Errorf("block = %#v, want cocoa beans not to replace short grass", b)
	}

	c := srv.join(t)
	if !c.send(t, clickBlock(protocol.UseItemActionClickAir, cube.Pos{}, 255)) {
		t.Error("session was closed after clicking air, which has no face")
	}
	if c.send(t, &packet.PlayerAction{EntityRuntimeID: 1, ActionType: protocol.PlayerActionStartBreak, BlockFace: -1}) {
		t.Error("session was not closed after breaking a face that does not exist")
	}
}

// eventually waits for f, called with mu held, to return true.
func eventually(t *testing.T, msg string, f func() bool, mu sync.Locker) {
	t.Helper()
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		mu.Lock()
		ok := f()
		mu.Unlock()
		if ok {
			return
		}
	}
	t.Fatal(msg)
}
