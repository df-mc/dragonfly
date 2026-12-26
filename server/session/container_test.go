package session_test

import (
	"testing"
	"time"

	"github.com/df-mc/dragonfly/server/block"
	"github.com/df-mc/dragonfly/server/block/cube"
	"github.com/df-mc/dragonfly/server/entity"
	"github.com/df-mc/dragonfly/server/item"
	"github.com/df-mc/dragonfly/server/player"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/go-gl/mathgl/mgl64"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// containerPos is the position of the container opened in tests. It is within reach of the client.
var containerPos = cube.Pos{0, 64, 2}

// TestContainerStaysOpen checks that containers that are still present and in reach are not mistaken for invalid ones.
func TestContainerStaysOpen(t *testing.T) {
	for _, test := range []struct {
		name            string
		block           world.Block
		container, slot byte
	}{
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
				p.SetHeldItems(stone, item.Stack{})
				p.OpenBlockContainer(containerPos, tx)
			})
			c.do(func(tx *world.Tx, p *player.Player) { p.Tick(tx, 0) })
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
	besideContainer := containerPos.Side(cube.FaceEast)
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

					inv := tx.Block(containerPos).(block.Container).Inventory(tx, containerPos)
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

// placeChest places a chest that pairs with a chest directly next to it.
func placeChest(tx *world.Tx, p *player.Player, pos cube.Pos) {
	block.NewChest().UseOnBlock(pos, cube.FaceUp, mgl64.Vec3{}, tx, p, &item.UseContext{})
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
