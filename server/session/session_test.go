package session_test

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/df-mc/dragonfly/server/block"
	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/entity"
	"github.com/df-mc/dragonfly/server/item"
	"github.com/df-mc/dragonfly/server/item/creative"
	"github.com/df-mc/dragonfly/server/player"
	"github.com/df-mc/dragonfly/server/player/chat"
	"github.com/df-mc/dragonfly/server/player/skin"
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

const (
	testName    = "Tester"
	testTimeout = 10 * time.Second
)

// clickedPos is the position of the block that a testClient is able to interact with.
var clickedPos = cube.Pos{2, 10, 0}

func init() {
	creative.RegisterItem(creative.Item{Stack: item.NewStack(item.Stick{}, 1)})
}

// testClient is a session.Conn that acts as the client of a player spawned in a world.
type testClient struct {
	t       *testing.T
	cache   bool
	in, out chan packet.Packet
	closed  chan struct{}
	once    sync.Once
	player  world.EntityRef[*player.Player]
	request int32
}

// newTestClient spawns a creative mode player in a new world that holds only the block passed, at clickedPos.
func newTestClient(t *testing.T, cache bool, b world.Block) *testClient {
	c := &testClient{t: t, cache: cache, in: make(chan packet.Packet), out: make(chan packet.Packet, 4096), closed: make(chan struct{})}
	log := slog.New(slog.DiscardHandler)
	w := world.Config{Log: log, Entities: entity.DefaultRegistry}.New()
	stopped := make(chan struct{})
	s := session.Config{
		Log:            log,
		MaxChunkRadius: 4,
		Chat:           chat.New(),
		List:           session.NewList(),
		HandleStop:     func(*world.Tx, session.Controllable) { close(stopped) },
	}.New(c)

	conf := player.Config{Session: s, Name: testName, UUID: uuid.New(), Skin: skin.New(64, 64), GameMode: world.GameModeCreative, Position: mgl64.Vec3{0.5, 10, 0.5}}
	handle := world.EntitySpawnOpts{Position: conf.Position, ID: conf.UUID}.New(player.Type, conf)
	s.SetHandle(handle, conf.Skin)
	c.player = world.NewEntityRef[*player.Player](handle)
	if _, err := world.Call(context.Background(), w, func(tx *world.Tx) (struct{}, error) {
		tx.SetBlock(clickedPos.Side(cube.FaceDown), block.Stone{}, nil)
		tx.SetBlock(clickedPos, b, nil)
		s.Spawn(tx.AddEntity(handle).(*player.Player), tx)
		return struct{}{}, nil
	}); err != nil {
		t.Fatalf("spawn player: %v", err)
	}
	t.Cleanup(func() {
		_ = c.Close()
		<-stopped
		_ = w.Close()
	})
	return c
}

// send sends a packet and returns everything received until it was handled. It returns false if the packet caused the
// session to be closed.
func (c *testClient) send(pk packet.Packet) ([]packet.Packet, bool) {
	c.t.Helper()
	// The session handles packets in order, so its response to the second packet marks the end of the first.
	for _, p := range []packet.Packet{pk, &packet.RequestChunkRadius{ChunkRadius: 4}} {
		select {
		case c.in <- p:
		case <-c.closed:
			return nil, false
		case <-time.After(testTimeout):
			c.t.Fatalf("timed out sending %T", p)
		}
	}
	return c.receive(func(pk packet.Packet) bool {
		_, ok := pk.(*packet.ChunkRadiusUpdated)
		return ok
	})
}

// receive returns all packets received up to and including the first that matches.
func (c *testClient) receive(match func(pk packet.Packet) bool) (received []packet.Packet, ok bool) {
	c.t.Helper()
	timeout := time.After(testTimeout)
	for {
		select {
		case pk := <-c.out:
			if received = append(received, pk); match(pk) {
				return received, true
			}
		case <-c.closed:
			return received, false
		case <-timeout:
			c.t.Fatal("timed out waiting for packet")
		}
	}
}

// requestStacks sends an item stack request with the actions passed and returns whether it was accepted.
func (c *testClient) requestStacks(filterStrings []string, actions ...protocol.StackRequestAction) bool {
	c.t.Helper()
	pks, ok := c.send(&packet.ItemStackRequest{Requests: []protocol.ItemStackRequest{{
		RequestID: c.nextRequest(), Actions: actions, FilterStrings: filterStrings,
	}}})
	if !ok {
		c.t.Fatal("item stack request closed the session")
	}
	return stackResponses(pks)[protocol.ItemStackResponseStatusOK] == 1
}

// nextRequest returns a new ID for an item stack request.
func (c *testClient) nextRequest() int32 {
	c.request -= 2
	return c.request
}

// stackResponses counts the item stack responses in the packets passed by their status.
func stackResponses(pks []packet.Packet) map[uint8]int {
	n := map[uint8]int{}
	for _, pk := range pks {
		if pk, ok := pk.(*packet.ItemStackResponse); ok {
			for _, resp := range pk.Responses {
				n[resp.Status]++
			}
		}
	}
	return n
}

// place returns an action that moves all items passed from an inventory slot to a container slot.
func (c *testClient) place(slot int, it item.Stack, container, containerSlot byte) protocol.StackRequestAction {
	c.t.Helper()
	c.do(func(_ *world.Tx, p *player.Player) { _ = p.Inventory().SetItem(slot, it) })

	var id int32
	if _, ok := c.receive(func(pk packet.Packet) bool {
		inv, ok := pk.(*packet.InventorySlot)
		if ok = ok && inv.WindowID == protocol.WindowIDInventory && inv.Slot == uint32(slot); ok {
			id = inv.NewItem.StackNetworkID
		}
		return ok
	}); !ok {
		c.t.Fatal("session closed")
	}
	a := &protocol.PlaceStackRequestAction{}
	a.Count = byte(it.Count())
	a.Source = protocol.StackRequestSlotInfo{Container: protocol.FullContainerName{ContainerID: protocol.ContainerInventory}, Slot: byte(slot), StackNetworkID: id}
	a.Destination = protocol.StackRequestSlotInfo{Container: protocol.FullContainerName{ContainerID: container}, Slot: containerSlot}
	return a
}

// takeResult returns an action that moves an item crafted in the next request to an inventory slot.
func (c *testClient) takeResult(slot byte) protocol.StackRequestAction {
	a := &protocol.TakeStackRequestAction{}
	a.Count = 1
	a.Source = protocol.StackRequestSlotInfo{Container: protocol.FullContainerName{ContainerID: protocol.ContainerCreatedOutput}, Slot: 50, StackNetworkID: c.request - 2}
	a.Destination = protocol.StackRequestSlotInfo{Container: protocol.FullContainerName{ContainerID: protocol.ContainerInventory}, Slot: slot}
	return a
}

// click sends a click on the block at a position.
func (c *testClient) click(pos cube.Pos, clickPos mgl32.Vec3) bool {
	c.t.Helper()
	_, ok := c.send(useItem(protocol.UseItemActionClickBlock, pos, clickPos))
	return ok
}

func useItem(action uint32, pos cube.Pos, clickPos mgl32.Vec3) packet.Packet {
	return &packet.InventoryTransaction{TransactionData: &protocol.UseItemTransactionData{
		ActionType: action, BlockPosition: blockPos(pos), BlockFace: int32(cube.FaceUp), ClickedPosition: clickPos,
	}}
}

func blockPos(pos cube.Pos) protocol.BlockPos {
	return protocol.BlockPos{int32(pos[0]), int32(pos[1]), int32(pos[2])}
}

// do runs f with the player of the client.
func (c *testClient) do(f func(tx *world.Tx, p *player.Player)) {
	c.t.Helper()
	if _, err := world.CallRef(context.Background(), c.player, func(tx *world.Tx, p *player.Player) (struct{}, error) {
		f(tx, p)
		return struct{}{}, nil
	}); err != nil {
		c.t.Fatalf("access player: %v", err)
	}
}

// item returns the item in an inventory slot of the player.
func (c *testClient) item(slot int) (it item.Stack) {
	c.t.Helper()
	c.do(func(_ *world.Tx, p *player.Player) { it, _ = p.Inventory().Item(slot) })
	return it
}

func (c *testClient) IdentityData() login.IdentityData {
	return login.IdentityData{DisplayName: testName}
}
func (c *testClient) ClientData() login.ClientData { return login.ClientData{} }
func (c *testClient) ClientCacheEnabled() bool     { return c.cache }
func (c *testClient) ChunkRadius() int             { return 4 }
func (c *testClient) Latency() time.Duration       { return 0 }
func (c *testClient) Flush() error                 { return nil }
func (c *testClient) RemoteAddr() net.Addr         { return &net.UDPAddr{} }

func (c *testClient) StartGameContext(context.Context, minecraft.GameData) error { return nil }

func (c *testClient) ReadPacket() (packet.Packet, error) {
	select {
	case pk := <-c.in:
		return pk, nil
	case <-c.closed:
		return nil, errors.New("closed")
	}
}

func (c *testClient) WritePacket(pk packet.Packet) error {
	select {
	case c.out <- pk:
	case <-c.closed:
	}
	return nil
}

func (c *testClient) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

// TestDistantBlockActionsLoadNoChunks verifies that clients cannot generate chunks by interacting with distant blocks.
func TestDistantBlockActionsLoadNoChunks(t *testing.T) {
	c := newTestClient(t, false, block.Stone{})
	for i, action := range []func(pos cube.Pos) packet.Packet{
		func(pos cube.Pos) packet.Packet {
			return useItem(protocol.UseItemActionClickBlock, pos, mgl32.Vec3{0.5, 1, 0.5})
		},
		func(pos cube.Pos) packet.Packet {
			return useItem(protocol.UseItemActionBreakBlock, pos, mgl32.Vec3{})
		},
		func(pos cube.Pos) packet.Packet {
			flags := protocol.NewInputFlags(packet.InputFlagCount)
			flags.Set(packet.InputFlagPerformBlockActions)
			return &packet.PlayerAuthInput{
				Position:     mgl32.Vec3{0.5, 11.62, 0.5},
				InputData:    flags,
				BlockActions: protocol.Option([]protocol.PlayerBlockAction{{Action: protocol.PlayerActionStartBreak, BlockPos: blockPos(pos)}}),
			}
		},
	} {
		pos := cube.Pos{100000 * (i + 1), 10, 0}
		if _, ok := c.send(action(pos)); !ok {
			t.Fatalf("action %v closed the session", i)
		}
		c.do(func(tx *world.Tx, _ *player.Player) {
			if _, loaded := tx.BlockLoaded(pos); loaded {
				t.Errorf("action %v loaded a distant chunk", i)
			}
		})
	}
}

// clickHandler records the click positions passed to HandleItemUseOnBlock.
type clickHandler struct {
	player.NopHandler
	clicks []mgl64.Vec3
}

func (h *clickHandler) HandleItemUseOnBlock(_ *player.Context, _ cube.Pos, _ cube.Face, clickPos mgl64.Vec3) {
	h.clicks = append(h.clicks, clickPos)
}

// TestClickedPositionValidation verifies that click positions are clamped to the block clicked, and that NaN and infinite
// ones are not used.
func TestClickedPositionValidation(t *testing.T) {
	c, h := newTestClient(t, false, block.Stone{}), &clickHandler{}
	c.do(func(_ *world.Tx, p *player.Player) { p.Handle(h) })

	nan, inf := float32(math.NaN()), float32(math.Inf(1))
	for _, clickPos := range []mgl32.Vec3{
		{nan, 1, 0}, {0, inf, 0}, {0, 1, -inf},
		// Holding the button to build a row of stairs keeps positions relative to the first block clicked.
		{0.5, 0.75, 1}, {0.5, 0.75, 0}, {0.5, 0.75, -1}, {0.5, 0.75, -2},
		// An open shulker box extends half a block beyond its own.
		{0.5, 1.5, -0.5},
		{1e30, 1, 0},
	} {
		if !c.click(clickedPos, clickPos) {
			t.Fatalf("click at %v closed the session", clickPos)
		}
	}
	expected := []mgl64.Vec3{{0.5, 0.75, 1}, {0.5, 0.75, 0}, {0.5, 0.75, 0}, {0.5, 0.75, 0}, {0.5, 1, 0}, {1, 1, 0}}
	c.do(func(*world.Tx, *player.Player) {
		if !slices.Equal(h.clicks, expected) {
			t.Errorf("expected clicks %v, got %v", expected, h.clicks)
		}
	})
}

// waitForChunk waits for the chunk that holds clickedPos and returns a request for a sub-chunk in it.
func (c *testClient) waitForChunk() *packet.SubChunkRequest {
	c.t.Helper()
	if _, ok := c.receive(func(pk packet.Packet) bool {
		chunk, ok := pk.(*packet.LevelChunk)
		return ok && chunk.Position == protocol.ChunkPos{}
	}); !ok {
		c.t.Fatal("session closed")
	}
	return &packet.SubChunkRequest{Offsets: []protocol.SubChunkOffset{{}}}
}

// subChunks returns the sub-chunks requested by a packet.
func (c *testClient) subChunks(req *packet.SubChunkRequest) ([]protocol.SubChunkEntry, bool) {
	c.t.Helper()
	pks, ok := c.send(req)
	for _, pk := range pks {
		if pk, ok := pk.(*packet.SubChunk); ok {
			return pk.SubChunkEntries, true
		}
	}
	return nil, ok
}

// TestSubChunkRequestDuplicates verifies that a sub-chunk is encoded only once per request.
func TestSubChunkRequestDuplicates(t *testing.T) {
	c := newTestClient(t, false, block.Stone{})
	req := c.waitForChunk()
	req.Offsets = make([]protocol.SubChunkOffset, 1024)
	req.Offsets[1023] = protocol.SubChunkOffset{0, 1, 0}

	entries, _ := c.subChunks(req)
	if len(entries) != 2 || entries[0].Offset != req.Offsets[0] || entries[1].Offset != req.Offsets[1023] {
		t.Errorf("expected one entry for each of the 2 unique offsets, got %v entries", len(entries))
	}
}

// TestPendingBlobLimit verifies that a client is disconnected only if it never sends the status of blobs.
func TestPendingBlobLimit(t *testing.T) {
	for _, acknowledge := range []bool{true, false} {
		c := newTestClient(t, true, block.Stone{})
		req, connected := c.waitForChunk(), true
		c.do(func(tx *world.Tx, _ *player.Player) { tx.SetBlock(cube.Pos{0, 20, 0}, block.Dirt{}, nil) })
		req.Offsets = append(req.Offsets, protocol.SubChunkOffset{0, 1, 0})
		for i := 0; i < 300 && connected; i++ {
			var entries []protocol.SubChunkEntry
			if entries, connected = c.subChunks(req); !connected || !acknowledge {
				continue
			}
			for _, entry := range entries {
				hash, ok := entry.BlobHash.Value()
				if !ok {
					t.Fatal("sub-chunk was sent without blob hash")
				}
				_, connected = c.send(&packet.ClientCacheBlobStatus{HitHashes: []uint64{hash, 1, 2, 3}})
			}
		}
		if connected != acknowledge {
			t.Errorf("acknowledge=%v: expected connected=%v, got %v", acknowledge, acknowledge, connected)
		}
	}
}

// craftCreative returns n item stack requests that each create a creative item without verifying any slots.
func (c *testClient) craftCreative(n int) *packet.ItemStackRequest {
	pk := &packet.ItemStackRequest{}
	for range n {
		pk.Requests = append(pk.Requests, protocol.ItemStackRequest{
			RequestID: c.nextRequest(),
			Actions:   []protocol.StackRequestAction{&protocol.CraftCreativeStackRequestAction{CreativeItemNetworkID: 1}},
		})
	}
	return pk
}

// TestItemStackRequestFlood verifies that the UI inventory is not resent for every action, and that the number of
// requests for which changes are cached is limited until the client acknowledges them.
func TestItemStackRequestFlood(t *testing.T) {
	c, responses, lastID := newTestClient(t, false, block.Stone{}), map[uint8]int{}, int32(0)
	// The UI inventory is sent once when spawning.
	c.send(&packet.Animate{})
	for range 3 {
		pks, ok := c.send(c.craftCreative(100))
		if !ok {
			t.Fatal("item stack requests closed the session")
		}
		for status, n := range stackResponses(pks) {
			responses[status] += n
		}
		for _, pk := range pks {
			switch pk := pk.(type) {
			case *packet.InventoryContent:
				if pk.WindowID == protocol.WindowIDUI {
					t.Fatal("UI inventory was resent during an item stack request")
				}
			case *packet.ItemStackResponse:
				if resp := pk.Responses[0]; resp.Status == protocol.ItemStackResponseStatusOK {
					lastID = resp.ContainerInfo[0].SlotInfo[0].StackNetworkID
				}
			}
		}
	}
	if ok, rejected := responses[protocol.ItemStackResponseStatusOK], responses[protocol.ItemStackResponseStatusError]; ok != 256 || rejected != 44 {
		t.Errorf("expected 256 accepted and 44 rejected requests, got %v and %v", ok, rejected)
	}

	take := c.takeResult(5).(*protocol.TakeStackRequestAction)
	take.Source.StackNetworkID = lastID
	if !c.requestStacks(nil, take) {
		t.Error("request that acknowledges all earlier changes was rejected")
	}
}

// TestInvalidPacketsCloseSession verifies that packets beyond the limits of a vanilla client close the session, and
// that those at the limits do not.
func TestInvalidPacketsCloseSession(t *testing.T) {
	text := func(msg string) packet.Packet {
		return &packet.Text{TextType: packet.TextTypeChat, SourceName: testName, Message: msg}
	}
	actions := func(n int) packet.Packet {
		req := protocol.ItemStackRequest{Actions: make([]protocol.StackRequestAction, n)}
		for i := range req.Actions {
			req.Actions[i] = &protocol.ConsumeStackRequestAction{}
		}
		return &packet.ItemStackRequest{Requests: []protocol.ItemStackRequest{req}}
	}
	requests := func(n int) packet.Packet {
		return &packet.ItemStackRequest{Requests: make([]protocol.ItemStackRequest, n)}
	}
	sign := func(title string) packet.Packet {
		return &packet.BookEdit{ActionType: packet.BookActionSign, Title: title}
	}
	page := func(text string) packet.Packet {
		return &packet.BookEdit{ActionType: packet.BookActionReplacePage, Text: text}
	}
	skinWith := func(f func(sk *protocol.Skin)) packet.Packet {
		pk := skinPacket("skin")
		f(&pk.Skin)
		return pk
	}
	for name, test := range map[string]struct {
		pk    packet.Packet
		valid bool
	}{
		"longest chat message":   {pk: text(strings.Repeat("龍", 512)), valid: true},
		"chat message too long":  {pk: text(strings.Repeat("a", 513))},
		"chat message not UTF-8": {pk: text("\xff")},

		"most stack request actions":     {pk: actions(512), valid: true},
		"too many stack request actions": {pk: actions(513)},
		"most stack requests":            {pk: requests(128), valid: true},
		"too many stack requests":        {pk: requests(129)},
		"too many sub-chunk offsets":     {pk: &packet.SubChunkRequest{Offsets: make([]protocol.SubChunkOffset, 1025)}},

		"longest book title":   {pk: sign(strings.Repeat("龍", 32)), valid: true},
		"book title too long":  {pk: sign(strings.Repeat("a", 33))},
		"book title not UTF-8": {pk: sign("\xff")},
		"book page not UTF-8":  {pk: page("\xff")},

		"animated skin": {pk: skinWith(func(sk *protocol.Skin) {
			sk.Animations = []protocol.SkinAnimation{{ImageWidth: 128, ImageHeight: 128 * 32, ImageData: make([]byte, 128*128*32*4), AnimationType: protocol.SkinAnimationBody128x128, FrameCount: 32}}
		}), valid: true},
		"skin geometry too large": {pk: skinWith(func(sk *protocol.Skin) {
			sk.SkinGeometry = []byte(`{"a":"` + strings.Repeat("a", 1<<20) + `"}`)
		})},
		"skin ID too long": {pk: skinWith(func(sk *protocol.Skin) { sk.FullID = strings.Repeat("a", 513) })},
		"too many skin animations": {pk: skinWith(func(sk *protocol.Skin) {
			sk.Animations = make([]protocol.SkinAnimation, 17)
			for i := range sk.Animations {
				sk.Animations[i].AnimationType = protocol.SkinAnimationHead
			}
		})},
		"skin images too large": {pk: skinWith(func(sk *protocol.Skin) {
			sk.SkinImageWidth, sk.SkinImageHeight, sk.SkinData = 2048, 1024, make([]byte, 2048*1024*4)
		})},
		// 65536*65536*4 overflows to 0 as uint32, which matches the length of the empty image.
		"skin dimensions overflow": {pk: skinWith(func(sk *protocol.Skin) {
			sk.CapeImageWidth, sk.CapeImageHeight = 1<<16, 1<<16
		})},
	} {
		t.Run(name, func(t *testing.T) {
			c := newTestClient(t, false, block.Stone{})
			c.do(func(_ *world.Tx, p *player.Player) {
				_ = p.Inventory().SetItem(0, item.NewStack(item.BookAndQuill{Pages: []string{""}}, 1))
			})
			if _, ok := c.send(test.pk); ok != test.valid {
				t.Errorf("expected session open=%v, got %v", test.valid, ok)
			}
		})
	}
}

// skinPacket returns a valid packet that changes the skin of the player to one with the ID passed.
func skinPacket(id string) *packet.PlayerSkin {
	return &packet.PlayerSkin{Skin: protocol.Skin{
		SkinID: id, FullID: id, SkinImageWidth: 64, SkinImageHeight: 64, SkinData: make([]byte, 64*64*4),
		SkinGeometry: []byte("{}"), SkinResourcePatch: []byte("{}"),
	}}
}

// TestSkinChangeRateLimit verifies that a client cannot broadcast a new skin with every packet, and that it gets back
// the skin that others see only once.
func TestSkinChangeRateLimit(t *testing.T) {
	c := newTestClient(t, false, block.Stone{})
	c.send(skinPacket("first"))
	for i, expected := range [][]string{{"first"}, nil} {
		var resent []string
		pks, _ := c.send(skinPacket("second"))
		for _, pk := range pks {
			if pk, ok := pk.(*packet.PlayerSkin); ok {
				resent = append(resent, pk.Skin.FullID)
			}
		}
		if !slices.Equal(resent, expected) {
			t.Errorf("rejected change %v: expected skins %v to be resent, got %v", i, expected, resent)
		}
	}
	c.do(func(_ *world.Tx, p *player.Player) {
		if id := p.Skin().FullID; id != "first" {
			t.Errorf("expected only the first skin to be applied, got %q", id)
		}
	})
}

// TestSignedBookAuthor verifies that the author of a book cannot be forged.
func TestSignedBookAuthor(t *testing.T) {
	c := newTestClient(t, false, block.Stone{})
	c.do(func(_ *world.Tx, p *player.Player) {
		_ = p.Inventory().SetItem(0, item.NewStack(item.BookAndQuill{Pages: []string{"text"}}, 1))
	})
	c.send(&packet.BookEdit{ActionType: packet.BookActionSign, Title: "title", Author: "Someone else"})
	if book, _ := c.item(0).Item().(item.WrittenBook); book.Author != testName || book.Title != "title" {
		t.Errorf("expected book by %q, got %#v", testName, book)
	}
}

// TestChunkRadiusLowerBound verifies that a client cannot request a negative chunk radius.
func TestChunkRadiusLowerBound(t *testing.T) {
	c := newTestClient(t, false, block.Stone{})
	pks, ok := c.send(&packet.RequestChunkRadius{ChunkRadius: -5})
	if !ok {
		t.Fatal("chunk radius request closed the session")
	}
	if pk := pks[len(pks)-1].(*packet.ChunkRadiusUpdated); pk.ChunkRadius != 1 {
		t.Errorf("expected chunk radius 1, got %v", pk.ChunkRadius)
	}
}

// TestAnvilNameValidation verifies that an anvil only applies names that a client can enter.
func TestAnvilNameValidation(t *testing.T) {
	c := newTestClient(t, false, block.Anvil{})
	c.click(clickedPos, mgl32.Vec3{0.5, 1, 0.5})
	if !c.requestStacks(nil, c.place(1, item.NewStack(item.Stick{}, 1), protocol.ContainerAnvilInput, 1)) {
		t.Fatal("could not place item in anvil")
	}
	rename := &protocol.CraftRecipeOptionalStackRequestAction{}
	for _, name := range []string{strings.Repeat("a", 51), "\xff"} {
		if c.requestStacks([]string{name}, rename) {
			t.Errorf("item was renamed to %q", name)
		}
	}
	if !c.requestStacks([]string{strings.Repeat("龍", 50)}, rename) {
		t.Error("item could not be renamed to a valid name")
	}

	// The client sends the current name of an item, which may have been set by the server.
	name := strings.Repeat("a", 60)
	if !c.requestStacks(nil, c.place(2, item.NewStack(item.Stick{}, 1).WithCustomName(name), protocol.ContainerAnvilInput, 1)) {
		t.Fatal("could not place item in anvil")
	}
	if !c.requestStacks([]string{name}, rename) {
		t.Error("item with a long name could not be used in an anvil")
	}
}

// TestLoomPatterns verifies that banners crafted from one stack do not share patterns, and that the number of patterns
// on a banner is limited.
func TestLoomPatterns(t *testing.T) {
	banner := func(patterns, count int) item.Stack {
		layers := make([]block.BannerPatternLayer, patterns, patterns+1)
		for i := range layers {
			layers[i].Type = block.BorderBannerPattern()
		}
		return item.NewStack(block.Banner{Patterns: layers}, count)
	}
	dye := func() item.Stack { return item.NewStack(item.Dye{Colour: item.ColourRed()}, 2) }

	c := newTestClient(t, false, block.Loom{})
	c.click(clickedPos, mgl32.Vec3{0.5, 1, 0.5})
	if !c.requestStacks(nil, c.place(1, banner(1, 2), protocol.ContainerLoomInput, 9), c.place(2, dye(), protocol.ContainerLoomDye, 10)) {
		t.Fatal("could not place items in loom")
	}
	for i, pattern := range []string{"bs", "ts"} {
		if !c.requestStacks(nil, &protocol.CraftLoomRecipeStackRequestAction{Pattern: pattern, TimesCrafted: 1}, c.takeResult(byte(5+i))) {
			t.Fatalf("could not craft pattern %q", pattern)
		}
	}
	if first := c.item(5).Item().(block.Banner); first.Patterns[1].Type != block.StripeBottomBannerPattern() {
		t.Error("crafting a second banner changed the pattern of the first")
	}

	if !c.requestStacks(nil, c.place(1, banner(6, 1), protocol.ContainerLoomInput, 9), c.place(2, dye(), protocol.ContainerLoomDye, 10)) {
		t.Fatal("could not place items in loom")
	}
	if c.requestStacks(nil, &protocol.CraftLoomRecipeStackRequestAction{Pattern: "bs", TimesCrafted: 1}) {
		t.Error("a seventh pattern was added to a banner")
	}
}
