package session_test

import (
	"errors"
	"log/slog"
	"net"
	"slices"
	"sync"
	"testing"
	"time"
	_ "unsafe" // Imported for compiler directives.

	"github.com/df-mc/dragonfly/server/block"
	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/entity"
	"github.com/df-mc/dragonfly/server/item"
	"github.com/df-mc/dragonfly/server/item/enchantment"
	"github.com/df-mc/dragonfly/server/item/recipe"
	"github.com/df-mc/dragonfly/server/player"
	"github.com/df-mc/dragonfly/server/player/chat"
	"github.com/df-mc/dragonfly/server/player/skin"
	"github.com/df-mc/dragonfly/server/session"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/go-gl/mathgl/mgl64"
	"github.com/google/uuid"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	craftingInputSlot = 28
	createdOutputSlot = 50
	anvilInputSlot    = 1
	planksRecipeID    = 1
	unknownStackID    = 1 << 30 // Never matches the ID of a stack, used to make a request fail.
)

func init() {
	recipe.Register(recipe.NewShapeless([]recipe.Item{item.NewStack(block.Log{Wood: block.OakWood()}, 1)}, item.NewStack(block.Planks{Wood: block.OakWood()}, 4), "crafting_table"))
}

// TestItemStackRequestSameSlot guards against duplicating a stack by moving it onto itself.
func TestItemStackRequestSameSlot(t *testing.T) {
	stone, arrows := item.NewStack(block.Stone{}, 32), item.NewStack(item.Arrow{}, 32)
	for name, action := range map[string]protocol.StackRequestAction{
		"transfer between aliases": place(16, slot(protocol.ContainerHotBar, 0, stone), slot(protocol.ContainerCombinedHotBarAndInventory, 0, stone)),
		"swap between aliases":     &protocol.SwapStackRequestAction{Source: slot(protocol.ContainerHotBar, 0, stone), Destination: slot(protocol.ContainerInventory, 0, stone)},
		"off-hand slots":           place(16, slot(protocol.ContainerOffhand, 1, arrows), slot(protocol.ContainerOffhand, 0, arrows)),
		"zero count":               place(0, slot(protocol.ContainerHotBar, 0, stone), slot(protocol.ContainerHotBar, 1, item.Stack{})),
	} {
		t.Run(name, func(t *testing.T) {
			c := newClient(t, newWorld(t, nil))
			c.do(func(_ *world.Tx, p *player.Player) { p.SetHeldItems(stone, arrows) })
			if _, ok := c.request(t, action); ok {
				t.Error("request was accepted")
			}
			c.do(func(_ *world.Tx, p *player.Player) {
				mainHand, offHand := p.HeldItems()
				expectStack(t, "main hand", mainHand, stone)
				expectStack(t, "off-hand", offHand, arrows)
			})
		})
	}
}

// TestItemStackRequestRejectedItem guards against losing or duplicating an item by moving it to a slot that refuses it.
func TestItemStackRequestRejectedItem(t *testing.T) {
	stone, helmet := item.NewStack(block.Stone{}, 32), item.NewStack(item.Helmet{Tier: item.ArmourTierDiamond{}}, 1)
	for name, action := range map[string]protocol.StackRequestAction{
		"swap":              &protocol.SwapStackRequestAction{Source: slot(protocol.ContainerHotBar, 0, stone), Destination: slot(protocol.ContainerArmor, 0, helmet)},
		"swap reversed":     &protocol.SwapStackRequestAction{Source: slot(protocol.ContainerArmor, 0, helmet), Destination: slot(protocol.ContainerHotBar, 0, stone)},
		"transfer armour":   place(1, slot(protocol.ContainerHotBar, 0, stone), slot(protocol.ContainerArmor, 1, item.Stack{})),
		"transfer off-hand": place(1, slot(protocol.ContainerHotBar, 0, stone), slot(protocol.ContainerOffhand, 1, item.Stack{})),
	} {
		t.Run(name, func(t *testing.T) {
			c := newClient(t, newWorld(t, nil))
			c.do(func(_ *world.Tx, p *player.Player) {
				p.SetHeldItems(stone, item.Stack{})
				p.Armour().SetHelmet(helmet)
			})
			if _, ok := c.request(t, action); ok {
				t.Error("request was accepted")
			}
			c.do(func(_ *world.Tx, p *player.Player) {
				mainHand, _ := p.HeldItems()
				expectStack(t, "main hand", mainHand, stone)
				expectStack(t, "helmet", p.Armour().Helmet(), helmet)
			})
		})
	}
}

// TestItemStackRequestRollback checks that a request of which the last action fails leaves nothing behind.
func TestItemStackRequestRollback(t *testing.T) {
	c := newClient(t, newWorld(t, nil))
	stone, totem := item.NewStack(block.Stone{}, 64), item.NewStack(item.Totem{}, 1)
	c.do(func(_ *world.Tx, p *player.Player) { p.SetHeldItems(stone, totem) })

	id, ok := c.request(t,
		place(10, slot(protocol.ContainerHotBar, 0, stone), slot(protocol.ContainerHotBar, 1, item.Stack{})),
		place(10, c.changed(protocol.ContainerHotBar, 0), slot(protocol.ContainerInventory, 9, item.Stack{})),
		&protocol.DropStackRequestAction{Count: 5, Source: c.changed(protocol.ContainerInventory, 0)},
		place(1, slot(protocol.ContainerOffhand, 1, totem), slot(protocol.ContainerHotBar, 2, item.Stack{})),
		failingAction(),
	)
	if ok {
		t.Fatal("request was accepted")
	}
	c.do(func(tx *world.Tx, p *player.Player) {
		mainHand, offHand := p.HeldItems()
		expectStack(t, "main hand", mainHand, stone)
		expectStack(t, "off-hand", offHand, totem)
		if n := len(p.Inventory().Items()); n != 1 {
			t.Errorf("inventory holds %v stacks after rollback, want 1", n)
		}
		expectEntities(t, tx, entity.ItemType, 0)
	})

	// A rejected request never changed anything, so later requests may not build upon it.
	source := slot(protocol.ContainerHotBar, 0, stone)
	source.StackNetworkID = id
	if _, ok := c.request(t, place(1, source, slot(protocol.ContainerHotBar, 1, item.Stack{}))); ok {
		t.Error("request that depends on a rejected request was accepted")
	}
}

// TestItemStackRequestCraftAndDrop checks that dropping part of a crafting result is only visible once the whole request
// is accepted.
func TestItemStackRequestCraftAndDrop(t *testing.T) {
	c := newClient(t, newWorld(t, nil))
	logs := item.NewStack(block.Log{Wood: block.OakWood()}, 2)
	c.do(func(_ *world.Tx, p *player.Player) { p.SetHeldItems(logs, item.Stack{}) })
	if _, ok := c.request(t, place(2, slot(protocol.ContainerHotBar, 0, logs), slot(protocol.ContainerCraftingInput, craftingInputSlot, item.Stack{}))); !ok {
		t.Fatal("placing logs in the crafting grid was rejected")
	}

	craft := func() []protocol.StackRequestAction {
		return []protocol.StackRequestAction{
			&protocol.CraftRecipeStackRequestAction{RecipeNetworkID: planksRecipeID, NumberOfCrafts: 1},
			&protocol.ConsumeStackRequestAction{},
			place(3, c.changed(protocol.ContainerCreatedOutput, createdOutputSlot), slot(protocol.ContainerHotBar, 1, item.Stack{})),
			&protocol.DropStackRequestAction{Count: 1, Source: c.changed(protocol.ContainerCreatedOutput, createdOutputSlot)},
		}
	}
	if _, ok := c.request(t, append(craft(), failingAction())...); ok {
		t.Fatal("request with failing action was accepted")
	}
	c.do(func(tx *world.Tx, _ *player.Player) { expectEntities(t, tx, entity.ItemType, 0) })

	// The logs must be back in the grid for these to succeed.
	for range 2 {
		if _, ok := c.request(t, craft()...); !ok {
			t.Fatal("valid craft was rejected")
		}
		c.do(func(_ *world.Tx, p *player.Player) {
			planks, _ := p.Inventory().Item(1)
			expectStack(t, "crafted planks", planks, item.NewStack(block.Planks{Wood: block.OakWood()}, 3))
			_ = p.Inventory().SetItem(1, item.Stack{})
		})
	}
	c.do(func(tx *world.Tx, _ *player.Player) { expectEntities(t, tx, entity.ItemType, 2) })
	if _, ok := c.request(t, craft()...); ok {
		t.Error("craft without ingredients was accepted")
	}
}

type cancelDropHandler struct{ player.NopHandler }

func (cancelDropHandler) HandleItemDrop(ctx *player.Context, _ item.Stack) { ctx.Cancel() }

// TestItemStackRequestCancelledDrop checks that an item stays in its slot if a player.Handler prevents dropping it.
func TestItemStackRequestCancelledDrop(t *testing.T) {
	c := newClient(t, newWorld(t, nil))
	stone := item.NewStack(block.Stone{}, 64)
	c.do(func(_ *world.Tx, p *player.Player) {
		p.Handle(cancelDropHandler{})
		p.SetHeldItems(stone, item.Stack{})
	})
	if _, ok := c.request(t, &protocol.DropStackRequestAction{Count: 10, Source: slot(protocol.ContainerHotBar, 0, stone)}); !ok {
		t.Error("request was rejected")
	}
	c.do(func(tx *world.Tx, p *player.Player) {
		mainHand, _ := p.HeldItems()
		expectStack(t, "main hand", mainHand, stone)
		expectEntities(t, tx, entity.ItemType, 0)
	})
}

// TestItemStackRequestAnvilLevels checks that levels are paid exactly once, and only for accepted requests.
func TestItemStackRequestAnvilLevels(t *testing.T) {
	c := newClient(t, newWorld(t, nil))
	stone := item.NewStack(block.Stone{}, 2)
	c.do(func(tx *world.Tx, p *player.Player) {
		tx.SetBlock(containerPos, block.Anvil{}, nil)
		p.SetExperienceLevel(1)
		p.SetHeldItems(stone, item.Stack{})
		p.OpenBlockContainer(containerPos, tx)
	})
	if _, ok := c.request(t, place(1, slot(protocol.ContainerHotBar, 0, stone), slot(protocol.ContainerAnvilInput, anvilInputSlot, item.Stack{}))); !ok {
		t.Fatal("placing an item in the anvil was rejected")
	}
	c.do(func(_ *world.Tx, p *player.Player) { stone, _ = p.HeldItems() })

	rename := &protocol.CraftRecipeOptionalStackRequestAction{}
	take := func(slotIndex byte) protocol.StackRequestAction {
		return place(1, c.changed(protocol.ContainerCreatedOutput, createdOutputSlot), slot(protocol.ContainerHotBar, slotIndex, item.Stack{}))
	}
	for _, test := range []struct {
		name     string
		actions  func() []protocol.StackRequestAction
		accepted bool
		levels   int
	}{
		{name: "failing", actions: func() []protocol.StackRequestAction {
			return []protocol.StackRequestAction{rename, take(1), failingAction()}
		}, levels: 1},
		{name: "twice", actions: func() []protocol.StackRequestAction {
			return []protocol.StackRequestAction{
				rename, take(1),
				place(1, slot(protocol.ContainerHotBar, 0, stone), c.changed(protocol.ContainerAnvilInput, anvilInputSlot)),
				rename, take(2),
			}
		}, levels: 1},
		{name: "valid", actions: func() []protocol.StackRequestAction {
			return []protocol.StackRequestAction{rename, take(1)}
		}, accepted: true, levels: 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, ok := c.request(t, test.actions()...); ok != test.accepted {
				t.Errorf("request accepted = %v, want %v", ok, test.accepted)
			}
			c.do(func(_ *world.Tx, p *player.Player) {
				if p.ExperienceLevel() != test.levels {
					t.Errorf("player has %v levels, want %v", p.ExperienceLevel(), test.levels)
				}
			})
		})
	}
}

// TestItemStackRequestCraftingBlockEffects checks that what crafting blocks do outside of inventories only happens once
// the whole request is accepted.
func TestItemStackRequestCraftingBlockEffects(t *testing.T) {
	type input struct {
		it              item.Stack
		container, slot byte
	}
	for _, test := range []struct {
		name    string
		block   world.Block
		inputs  []input
		actions []protocol.StackRequestAction
		// happened returns whether the effect of the request took place.
		happened func(tx *world.Tx, p *player.Player) bool
	}{
		{
			name:  "enchanting table",
			block: block.EnchantingTable{},
			inputs: []input{
				{it: item.NewStack(item.Sword{Tier: item.ToolTierDiamond}, 1), container: protocol.ContainerEnchantingInput, slot: 0x0e},
				{it: item.NewStack(item.LapisLazuli{}, 3), container: protocol.ContainerEnchantingMaterial, slot: 0x0f},
			},
			actions:  []protocol.StackRequestAction{&protocol.CraftRecipeStackRequestAction{RecipeNetworkID: 2}},
			happened: func(_ *world.Tx, p *player.Player) bool { return p.ExperienceLevel() == 27 },
		},
		{
			name:  "grindstone",
			block: block.Grindstone{},
			inputs: []input{{
				it:        item.NewStack(item.Sword{Tier: item.ToolTierDiamond}, 1).WithEnchantments(item.NewEnchantment(enchantment.Sharpness, 5)),
				container: protocol.ContainerGrindstoneInput, slot: 0x10,
			}},
			actions: []protocol.StackRequestAction{&protocol.CraftGrindstoneRecipeStackRequestAction{}},
			happened: func(tx *world.Tx, p *player.Player) bool {
				for e := range tx.Entities() {
					if e.H().Type() == entity.ExperienceOrbType {
						return true
					}
				}
				return p.ExperienceProgress() > 0
			},
		},
		{
			name:   "beacon",
			block:  block.Beacon{}.DecodeNBT(map[string]any{"Levels": int32(1)}).(world.Block),
			inputs: []input{{it: item.NewStack(item.IronIngot{}, 1), container: protocol.ContainerBeaconPayment, slot: 0x1b}},
			actions: []protocol.StackRequestAction{
				&protocol.BeaconPaymentStackRequestAction{PrimaryEffect: 1},
				&protocol.DestroyStackRequestAction{Count: 1},
			},
			happened: func(tx *world.Tx, _ *player.Player) bool {
				return tx.Block(containerPos).(block.Beacon).Primary != nil
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := newClient(t, newWorld(t, nil))
			c.do(func(tx *world.Tx, p *player.Player) {
				for x := -1; x <= 1; x++ {
					for z := -1; z <= 1; z++ {
						tx.SetBlock(containerPos.Add(cube.Pos{x, -1, z}), block.Iron{}, nil)
					}
				}
				tx.SetBlock(containerPos, test.block, nil)
				p.SetExperienceLevel(30)
				for i, in := range test.inputs {
					_ = p.Inventory().SetItem(i, in.it)
				}
				p.OpenBlockContainer(containerPos, tx)
			})
			for i, in := range test.inputs {
				if _, ok := c.request(t, place(byte(in.it.Count()), slot(protocol.ContainerHotBar, byte(i), in.it), slot(in.container, in.slot, item.Stack{}))); !ok {
					t.Fatalf("placing input %v was rejected", i)
				}
			}

			expect := func(want bool) {
				t.Helper()
				c.do(func(tx *world.Tx, p *player.Player) {
					if got := test.happened(tx, p); got != want {
						t.Errorf("effect took place = %v, want %v", got, want)
					}
				})
			}
			if _, ok := c.request(t, append(slices.Clone(test.actions), failingAction())...); ok {
				t.Fatal("request with failing action was accepted")
			}
			expect(false)
			// This only succeeds if the inputs were returned by the rejected request.
			if _, ok := c.request(t, test.actions...); !ok {
				t.Fatal("valid request was rejected")
			}
			expect(true)
		})
	}
}

// TestItemStackRequestSwapFurnaceResult checks that swapping an item with a furnace result grants its experience.
func TestItemStackRequestSwapFurnaceResult(t *testing.T) {
	c := newClient(t, newWorld(t, nil))
	stone, iron := item.NewStack(block.Stone{}, 1), item.NewStack(item.IronIngot{}, 1)
	c.do(func(tx *world.Tx, p *player.Player) {
		furnace := block.NewFurnace(cube.North).DecodeNBT(map[string]any{"StoredXPInt": int16(1)}).(block.Furnace)
		_ = furnace.Inventory(tx, containerPos).SetItem(2, iron)
		tx.SetBlock(containerPos, furnace, nil)
		p.SetHeldItems(stone, item.Stack{})
		p.OpenBlockContainer(containerPos, tx)
	})
	if _, ok := c.request(t, &protocol.SwapStackRequestAction{
		Source:      slot(protocol.ContainerHotBar, 0, stone),
		Destination: slot(protocol.ContainerFurnaceResult, 2, iron),
	}); !ok {
		t.Fatal("request was rejected")
	}
	c.do(func(tx *world.Tx, p *player.Player) {
		if xp := tx.Block(containerPos).(block.Furnace).Experience(); xp != 0 {
			t.Errorf("furnace still holds %v experience", xp)
		}
	})
}

// client is a player connected through a fake connection, so that requests pass through the same code as those of an
// actual client.
type client struct {
	conn   *conn
	handle *world.EntityHandle
	nextID int32
}

// newWorld returns a World that is closed when the test ends.
func newWorld(t *testing.T, destination func(dim world.Dimension) *world.World) *world.World {
	w := world.Config{Log: slog.New(slog.DiscardHandler), PortalDestination: destination}.New()
	t.Cleanup(func() { _ = w.Close() })
	return w
}

// newClient spawns a client in a World.
func newClient(t *testing.T, w *world.World) *client {
	c := &client{conn: &conn{
		id:        uuid.New(),
		requests:  make(chan packet.Packet),
		responses: make(chan protocol.ItemStackResponse, 16),
		closes:    make(chan struct{}, 16),
		closed:    make(chan struct{}),
	}, nextID: -1}
	s := session.Config{
		Log:            slog.New(slog.DiscardHandler),
		MaxChunkRadius: 2,
		Chat:           chat.New(),
		List:           session.NewList(),
		HandleStop:     func(*world.Tx, session.Controllable) {},
	}.New(c.conn)
	c.handle = world.EntitySpawnOpts{Position: mgl64.Vec3{0.5, 64, 0.5}, ID: c.conn.id}.New(player.Type, player.Config{
		Session: s, UUID: c.conn.id, Name: "client", Position: mgl64.Vec3{0.5, 64, 0.5},
	})
	s.SetHandle(c.handle, skin.Skin{})
	if err := w.Do(func(tx *world.Tx) { s.Spawn(tx.AddEntity(c.handle).(*player.Player), tx) }).Wait(t.Context()); err != nil {
		t.Fatalf("spawn client: %v", err)
	}
	t.Cleanup(func() { c.do(func(_ *world.Tx, p *player.Player) { _ = p.Close() }) })
	return c
}

// do runs f with the player of the client and waits for it to finish.
func (c *client) do(f func(tx *world.Tx, p *player.Player)) {
	<-player.Do(c.handle, f).Done()
}

// request sends an item stack request and returns its ID and whether it was accepted.
func (c *client) request(t *testing.T, actions ...protocol.StackRequestAction) (int32, bool) {
	t.Helper()
	id := c.nextID
	c.nextID -= 2
	c.conn.requests <- &packet.ItemStackRequest{Requests: []protocol.ItemStackRequest{{RequestID: id, Actions: actions, FilterStrings: []string{"renamed"}}}}
	select {
	case resp := <-c.conn.responses:
		if resp.RequestID != id {
			t.Fatalf("got response to request %v, want %v", resp.RequestID, id)
		}
		return id, resp.Status == protocol.ItemStackResponseStatusOK
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for item stack response")
		return 0, false
	}
}

// changed returns slot info for a slot that was changed by an earlier action in the next request sent.
func (c *client) changed(container, index byte) protocol.StackRequestSlotInfo {
	return protocol.StackRequestSlotInfo{Container: protocol.FullContainerName{ContainerID: container}, Slot: index, StackNetworkID: c.nextID}
}

// slot returns slot info for a slot that the client expects to hold the item passed.
func slot(container, index byte, it item.Stack) protocol.StackRequestSlotInfo {
	return protocol.StackRequestSlotInfo{Container: protocol.FullContainerName{ContainerID: container}, Slot: index, StackNetworkID: itemID(it)}
}

// place returns an action that moves count items between two slots.
func place(count byte, from, to protocol.StackRequestSlotInfo) protocol.StackRequestAction {
	a := &protocol.PlaceStackRequestAction{}
	a.Count, a.Source, a.Destination = count, from, to
	return a
}

// failingAction returns an action that causes the request to be rejected.
func failingAction() protocol.StackRequestAction {
	invalid := slot(protocol.ContainerInventory, 35, item.Stack{})
	invalid.StackNetworkID = unknownStackID
	return place(1, invalid, slot(protocol.ContainerInventory, 34, item.Stack{}))
}

func expectStack(t *testing.T, name string, got, want item.Stack) {
	t.Helper()
	if !got.Equal(want) {
		t.Errorf("%v holds %v, want %v", name, got, want)
	}
}

func expectEntities(t *testing.T, tx *world.Tx, entityType world.EntityType, want int) {
	t.Helper()
	var got int
	for e := range tx.Entities() {
		if e.H().Type() == entityType {
			got++
		}
	}
	if got != want {
		t.Errorf("world holds %v %v entities, want %v", got, entityType.EncodeEntity(), want)
	}
}

//go:linkname itemID github.com/df-mc/dragonfly/server/item.id
func itemID(s item.Stack) int32

// conn is a session.Conn that reads the requests of a client and records the responses to it.
type conn struct {
	session.Conn

	id        uuid.UUID
	requests  chan packet.Packet
	responses chan protocol.ItemStackResponse
	closes    chan struct{}

	once   sync.Once
	closed chan struct{}
}

func (c *conn) IdentityData() login.IdentityData {
	return login.IdentityData{DisplayName: "client", Identity: c.id.String()}
}
func (*conn) ClientCacheEnabled() bool { return false }
func (*conn) ChunkRadius() int         { return 2 }
func (*conn) Flush() error             { return nil }
func (*conn) RemoteAddr() net.Addr     { return &net.UDPAddr{} }

func (c *conn) ReadPacket() (packet.Packet, error) {
	select {
	case pk := <-c.requests:
		return pk, nil
	case <-c.closed:
		return nil, errors.New("connection closed")
	}
}

func (c *conn) WritePacket(pk packet.Packet) error {
	switch pk := pk.(type) {
	case *packet.ItemStackResponse:
		c.responses <- pk.Responses[0]
	case *packet.ContainerClose:
		c.closes <- struct{}{}
	}
	return nil
}

func (c *conn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}
