package session_test

import (
	"slices"
	"testing"
	"time"

	"github.com/df-mc/dragonfly/server/block"
	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/entity"
	"github.com/df-mc/dragonfly/server/item"
	"github.com/df-mc/dragonfly/server/item/inventory"
	"github.com/df-mc/dragonfly/server/player"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/go-gl/mathgl/mgl64"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// containerPos is the position of the container opened in tests. It is within reach of the client.
var containerPos = cube.Pos{0, 64, 2}

// besideContainer is a position next to containerPos at which a chest forms a double chest with one at containerPos.
var besideContainer = containerPos.Side(cube.FaceEast)

// TestContainerStaysOpen checks that containers that are still present and in reach are not mistaken for invalid ones.
func TestContainerStaysOpen(t *testing.T) {
	for _, test := range []struct {
		name            string
		block           world.Block
		double          bool
		container, slot byte
	}{
		{name: "double chest", block: block.NewChest(), double: true, container: protocol.ContainerLevelEntity, slot: 30},
		{name: "chest", block: block.NewChest(), container: protocol.ContainerLevelEntity},
		{name: "ender chest", block: block.NewEnderChest(), container: protocol.ContainerLevelEntity},
		{name: "barrel", block: block.NewBarrel(), container: protocol.ContainerBarrel},
		{name: "shulker box", block: block.NewShulkerBox(), container: protocol.ContainerShulkerBox},
		{name: "hopper", block: block.NewHopper(), container: protocol.ContainerLevelEntity},
		{name: "furnace", block: block.NewFurnace(cube.North), container: protocol.ContainerFurnaceIngredient},
		{name: "brewing stand", block: block.NewBrewingStand(), container: protocol.ContainerBrewingStandInput},
		{name: "anvil", block: block.Anvil{}, container: protocol.ContainerAnvilInput, slot: 0x01},
		{name: "stonecutter", block: block.Stonecutter{}, container: protocol.ContainerStonecutterInput, slot: 0x03},
		{name: "loom", block: block.Loom{}, container: protocol.ContainerLoomInput, slot: 0x09},
		{name: "enchanting table", block: block.EnchantingTable{}, container: protocol.ContainerEnchantingInput, slot: 0x0e},
		{name: "grindstone", block: block.Grindstone{}, container: protocol.ContainerGrindstoneInput, slot: 0x10},
		{name: "beacon", block: block.Beacon{}, container: protocol.ContainerBeaconPayment, slot: 0x1b},
		{name: "crafting table", block: block.CraftingTable{}, container: protocol.ContainerCraftingInput, slot: 0x20},
		{name: "smithing table", block: block.SmithingTable{}, container: protocol.ContainerSmithingTableInput, slot: 0x33},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := newClient(t, newWorld(t, nil))
			stone := item.NewStack(block.Stone{}, 1)
			c.do(func(tx *world.Tx, p *player.Player) {
				tx.SetBlock(containerPos, test.block, nil)
				if test.double {
					placeChest(tx, p, besideContainer)
				}
				p.SetHeldItems(stone, item.Stack{})
				p.OpenBlockContainer(containerPos, tx)
			})
			for range 3 {
				c.do(func(tx *world.Tx, p *player.Player) { p.Tick(tx, 0) })
			}
			if _, ok := c.request(t, place(1, slot(protocol.ContainerHotBar, 0, stone), slot(test.container, test.slot, item.Stack{}))); !ok {
				t.Error("placing an item in the open container was rejected")
			}
			if len(c.conn.closes) != 0 {
				t.Error("container was closed")
			}
		})
	}
}

// TestContainerInvalidated checks that a container can no longer be accessed as soon as it is gone or out of reach, and
// that it is closed even if the client sends no requests.
func TestContainerInvalidated(t *testing.T) {
	for _, test := range []struct {
		name       string
		block      func() world.Block
		prepare    func(tx *world.Tx, p *player.Player)
		invalidate func(tx *world.Tx, p *player.Player)
	}{
		{
			name:       "broken shulker box",
			block:      func() world.Block { return block.NewShulkerBox() },
			invalidate: func(_ *world.Tx, p *player.Player) { p.BreakBlock(containerPos) },
		},
		{
			name:       "replaced barrel",
			block:      func() world.Block { return block.NewBarrel() },
			invalidate: func(tx *world.Tx, _ *player.Player) { tx.SetBlock(containerPos, block.NewBarrel(), nil) },
		},
		{
			name:       "chest becoming double",
			block:      func() world.Block { return block.NewChest() },
			invalidate: func(tx *world.Tx, p *player.Player) { placeChest(tx, p, besideContainer) },
		},
		{
			name:       "double chest becoming single",
			block:      func() world.Block { return block.NewChest() },
			prepare:    func(tx *world.Tx, p *player.Player) { placeChest(tx, p, besideContainer) },
			invalidate: func(_ *world.Tx, p *player.Player) { p.BreakBlock(besideContainer) },
		},
		{
			name:       "double chest losing its other half",
			block:      func() world.Block { return block.NewChest() },
			prepare:    func(tx *world.Tx, p *player.Player) { placeChest(tx, p, besideContainer) },
			invalidate: func(tx *world.Tx, _ *player.Player) { tx.SetBlock(besideContainer, nil, nil) },
		},
		{
			name:       "replaced ender chest",
			block:      func() world.Block { return block.NewEnderChest() },
			invalidate: func(tx *world.Tx, _ *player.Player) { tx.SetBlock(containerPos, block.NewEnderChest(), nil) },
		},
		{
			name:       "out of reach",
			block:      func() world.Block { return block.NewBarrel() },
			invalidate: func(_ *world.Tx, p *player.Player) { p.Teleport(mgl64.Vec3{0.5, 64, 14.5}) },
		},
	} {
		for _, requested := range []bool{true, false} {
			name := test.name + "/tick"
			if requested {
				name = test.name + "/request"
			}
			t.Run(name, func(t *testing.T) {
				c := newClient(t, newWorld(t, nil))
				diamonds := item.NewStack(item.Diamond{}, 64)
				var index int
				c.do(func(tx *world.Tx, p *player.Player) {
					tx.SetBlock(containerPos, test.block(), nil)
					if test.prepare != nil {
						test.prepare(tx, p)
					}
					p.OpenBlockContainer(containerPos, tx)

					inv := p.EnderChestInventory()
					if container, ok := tx.Block(containerPos).(block.Container); ok {
						inv = container.Inventory(tx, containerPos)
					}
					_, _ = inv.AddItem(diamonds)
					index, _ = inv.First(diamonds)
					diamonds, _ = inv.Item(index)
				})
				if len(c.conn.closes) != 0 {
					t.Fatal("container was closed before it was invalidated")
				}
				c.do(test.invalidate)
				if !requested {
					c.do(func(tx *world.Tx, p *player.Player) { p.Tick(tx, 0) })
				} else if _, ok := c.request(t, place(64, slot(protocol.ContainerLevelEntity, byte(index), diamonds), slot(protocol.ContainerHotBar, 0, item.Stack{}))); ok {
					t.Error("taking an item from the container was accepted")
				}
				c.expectClose(t)
			})
		}
	}
}

// TestContainerLeaveWorld checks that leaving a world by any means closes the container left behind.
func TestContainerLeaveWorld(t *testing.T) {
	for name, leave := range map[string]func(tx *world.Tx, p *player.Player, destination *world.World){
		"portal": func(tx *world.Tx, p *player.Player, _ *world.World) { p.TravelThroughPortal(tx, world.End) },
		"respawn": func(_ *world.Tx, p *player.Player, _ *world.World) {
			p.Hurt(100, entity.VoidDamageSource{})
			p.Respawn()
		},
		"entity transfer": func(tx *world.Tx, p *player.Player, destination *world.World) {
			handle := tx.RemoveEntity(p)
			destination.Do(func(tx *world.Tx) { tx.AddEntity(handle) })
		},
	} {
		t.Run(name, func(t *testing.T) {
			destination := newWorld(t, nil)
			source := newWorld(t, func(world.Dimension) *world.World { return destination })
			c := newClient(t, source)
			diamonds := item.NewStack(item.Diamond{}, 64)
			c.do(func(tx *world.Tx, p *player.Player) {
				barrel := block.NewBarrel()
				_ = barrel.Inventory(tx, containerPos).SetItem(0, diamonds)
				tx.SetBlock(containerPos, barrel, nil)
				p.OpenBlockContainer(containerPos, tx)
				if !tx.Block(containerPos).(block.Barrel).Open {
					t.Error("barrel did not open")
				}
			})
			c.do(func(tx *world.Tx, p *player.Player) { leave(tx, p, destination) })

			if _, ok := c.request(t, place(64, slot(protocol.ContainerLevelEntity, 0, diamonds), slot(protocol.ContainerHotBar, 0, item.Stack{}))); ok {
				t.Error("taking an item from a container in another world was accepted")
			}
			c.expectClose(t)
			<-source.Do(func(tx *world.Tx) {
				if tx.Block(containerPos).(block.Barrel).Open {
					t.Error("barrel is still open after its only viewer left")
				}
			}).Done()
		})
	}
}

// TestVirtualContainer checks that containers of menu libraries, which no block backs, stay open until the player leaves
// the world.
func TestVirtualContainer(t *testing.T) {
	w, destination := newWorld(t, nil), newWorld(t, nil)
	c := newClient(t, w)
	inv, diamonds := inventory.New(27, nil), item.NewStack(item.Diamond{}, 64)
	_ = inv.SetItem(0, diamonds)
	c.do(func(tx *world.Tx, p *player.Player) {
		p.Teleport(mgl64.Vec3{100.5, 64, 100.5})
		c.session.OpenVirtualContainer(inv)
		p.Tick(tx, 0)
	})
	if _, ok := c.request(t, place(32, slot(protocol.ContainerLevelEntity, 0, diamonds), slot(protocol.ContainerHotBar, 0, item.Stack{}))); !ok {
		t.Error("taking an item from the container was rejected")
	}
	if len(c.conn.closes) != 0 {
		t.Error("container was closed")
	}

	c.do(func(tx *world.Tx, p *player.Player) {
		handle := tx.RemoveEntity(p)
		destination.Do(func(tx *world.Tx) { tx.AddEntity(handle) })
	})
	c.expectClose(t)
}

// TestContainerOpenedAfterWorldSwitch checks that the session noticing a world switch does not close a container that
// was already opened in the new world.
func TestContainerOpenedAfterWorldSwitch(t *testing.T) {
	w, destination := newWorld(t, nil), newWorld(t, nil)
	c := newClient(t, w)
	c.do(func(tx *world.Tx, p *player.Player) {
		handle := tx.RemoveEntity(p)
		destination.Do(func(tx *world.Tx) {
			tx.SetBlock(containerPos, block.NewBarrel(), nil)
			tx.AddEntity(handle).(*player.Player).OpenBlockContainer(containerPos, tx)
		})
	})
	// Chunks of the new world are only sent after the session noticed the switch.
	c.waitInView()
	c.request(t, failingAction())
	if len(c.conn.closes) != 0 {
		t.Error("container in the new world was closed")
	}
}

// TestDoubleChestHalfRemoved checks that a chest keeps only its own items if the other half is removed without breaking
// it, and that breaking the chest afterwards does not place it back.
func TestDoubleChestHalfRemoved(t *testing.T) {
	for name, accessed := range map[string]bool{"accessed": true, "not accessed": false} {
		t.Run(name, func(t *testing.T) {
			newClient(t, newWorld(t, nil)).do(func(tx *world.Tx, p *player.Player) {
				tx.SetBlock(containerPos, block.NewChest(), nil)
				placeChest(tx, p, besideContainer)
				inv := tx.Block(containerPos).(block.Chest).Inventory(tx, containerPos)
				for i := range inv.Size() {
					_ = inv.SetItem(i, item.NewStack(item.Diamond{}, 1))
				}
				tx.SetBlock(besideContainer, nil, nil)

				if accessed {
					inv = tx.Block(containerPos).(block.Chest).Inventory(tx, containerPos)
					if inv.Size() != 27 || len(inv.Items()) != 27 {
						t.Errorf("remaining half holds %v items in %v slots, want 27 in 27", len(inv.Items()), inv.Size())
					}
				}
				p.BreakBlock(containerPos)
				if b := tx.Block(containerPos); b != (block.Air{}) {
					t.Errorf("found %T after breaking the chest", b)
				}
				expectEntities(t, tx, entity.ItemType, 28) // 27 diamonds and the chest itself.
			})
		})
	}
}

// TestReplacedEnderChestStaysOpen checks that the viewer of an ender chest that was replaced does not close the lid of
// the new ender chest on someone else.
func TestReplacedEnderChestStaysOpen(t *testing.T) {
	w := newWorld(t, nil)
	stale, viewer := newClient(t, w), newClient(t, w)
	viewer.waitInView()
	stale.do(func(tx *world.Tx, p *player.Player) {
		tx.SetBlock(containerPos, block.NewEnderChest(), nil)
		p.OpenBlockContainer(containerPos, tx)

		tx.SetBlock(containerPos, block.NewEnderChest(), nil)
		other, _ := viewer.handle.Entity(tx)
		other.(*player.Player).OpenBlockContainer(containerPos, tx)
		p.Tick(tx, 0)
	})
	stale.expectClose(t)

	// Packets are sent in order, so the lid would have closed before the response to this.
	viewer.request(t, failingAction())
	if len(viewer.conn.lidCloses) != 0 {
		t.Error("lid of the new ender chest closed")
	}
}

// placeChest places a chest that pairs with a chest directly next to it.
func placeChest(tx *world.Tx, p *player.Player, pos cube.Pos) {
	block.NewChest().UseOnBlock(pos, cube.FaceUp, mgl64.Vec3{}, tx, p, &item.UseContext{})
}

// waitInView waits until the client views the chunk that containerPos is in.
func (c *client) waitInView() {
	c.t.Helper()
	for range 500 {
		var inView bool
		c.do(func(tx *world.Tx, _ *player.Player) {
			inView = slices.Contains(tx.Viewers(containerPos.Vec3()), world.Viewer(c.session))
		})
		if inView {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	c.t.Fatal("container never came into view")
}

// expectClose waits for the server to close the container opened by the client.
func (c *client) expectClose(t *testing.T) {
	t.Helper()
	select {
	case <-c.conn.closes:
	case <-time.After(5 * time.Second):
		t.Error("container was not closed for the client")
	}
}
