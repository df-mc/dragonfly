package session

import (
	"fmt"
	"github.com/df-mc/dragonfly/server/block"
	"github.com/df-mc/dragonfly/server/entity"
	"github.com/df-mc/dragonfly/server/event"
	"github.com/df-mc/dragonfly/server/item"
	"github.com/df-mc/dragonfly/server/item/inventory"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"time"
)

// ItemStackRequestHandler handles the ItemStackRequest packet. It handles the actions done within the
// inventory.
type ItemStackRequestHandler struct {
	currentRequest int32

	changes         map[inventorySlot]changeInfo
	responseChanges map[int32]map[inventorySlot]responseChange

	pendingResults []item.Stack
	// pendingEffects holds changes outside of inventories, such as dropping items. They cannot be reverted, so they only
	// run once the request is resolved.
	pendingEffects []func()
	// pendingDrops holds the slots that pendingEffects drops an item from. Nothing may be moved into these, so that the
	// item still fits if dropping it is cancelled.
	pendingDrops map[inventorySlot]struct{}
	levelsSpent  int // Experience levels to deduct once the request is resolved.

	current       time.Time
	ignoreDestroy bool
}

// responseChange represents a change in a specific item stack response. It holds the timestamp of the
// response which is used to get rid of changes that the client will have received.
type responseChange struct {
	id        int32
	timestamp time.Time
}

// changeInfo holds information on a slot changed by an item stack request, used for reverting and responding to it.
type changeInfo struct {
	// before is the item that was in the slot before the request.
	before item.Stack
	// slots holds the slot as the client knows it for every container ID that the request referred to it with.
	slots map[byte]byte
}

// Handle ...
func (h *ItemStackRequestHandler) Handle(p packet.Packet, s *Session, tx *world.Tx, c Controllable) error {
	pk := p.(*packet.ItemStackRequest)
	h.current = time.Now()

	s.inTransaction.Store(true)
	defer s.inTransaction.Store(false)

	for _, req := range pk.Requests {
		if err := h.handleRequest(req, s, tx, c); err != nil {
			// Item stacks being out of sync isn't uncommon, so don't error. Just debug the error and let the
			// revert do its work.
			s.conf.Log.Debug("process packet: ItemStackRequest: resolve item stack request: " + err.Error())
		}
	}
	return nil
}

// handleRequest resolves a single item stack request from the client.
func (h *ItemStackRequestHandler) handleRequest(req protocol.ItemStackRequest, s *Session, tx *world.Tx, c Controllable) (err error) {
	h.currentRequest = req.RequestID
	defer func() {
		if err == nil {
			err = h.resolve(req.RequestID, s, c)
		}
		if err != nil {
			h.reject(req.RequestID, s)
		}
	}()

	s.CloseInvalidContainer(tx, c)

	for _, action := range req.Actions {
		switch a := action.(type) {
		case *protocol.TakeStackRequestAction:
			err = h.handleTake(a, s, tx, c)
		case *protocol.PlaceStackRequestAction:
			err = h.handlePlace(a, s, tx, c)
		case *protocol.SwapStackRequestAction:
			err = h.handleSwap(a, s, tx, c)
		case *protocol.DestroyStackRequestAction:
			err = h.handleDestroy(a, s, tx, c)
		case *protocol.DropStackRequestAction:
			err = h.handleDrop(a, s, tx, c)
		case *protocol.BeaconPaymentStackRequestAction:
			err = h.handleBeaconPayment(a, s, tx)
		case *protocol.CraftRecipeStackRequestAction:
			if s.containerOpened.Load() {
				var special bool
				switch tx.Block(*s.openedPos.Load()).(type) {
				case block.SmithingTable:
					err, special = h.handleSmithing(a, s, tx), true
				case block.Stonecutter:
					err, special = h.handleStonecutting(a, s, tx), true
				case block.EnchantingTable:
					err, special = h.handleEnchant(a, s, tx, c), true
				}
				if special {
					// This was a "special action" and was handled, so we can move onto the next action.
					break
				}
			}
			err = h.handleCraft(a, s, tx)
		case *protocol.AutoCraftRecipeStackRequestAction:
			err = h.handleAutoCraft(a, s, tx)
		case *protocol.CraftRecipeOptionalStackRequestAction:
			err = h.handleCraftRecipeOptional(a, s, req.FilterStrings, c, tx)
		case *protocol.CraftLoomRecipeStackRequestAction:
			err = h.handleLoomCraft(a, s, tx)
		case *protocol.CraftGrindstoneRecipeStackRequestAction:
			err = h.handleGrindstoneCraft(s, tx, c)
		case *protocol.CraftCreativeStackRequestAction:
			err = h.handleCreativeCraft(a, s, tx, c)
		case *protocol.MineBlockStackRequestAction:
			err = h.handleMineBlock(a, s, tx)
		case *protocol.CreateStackRequestAction:
			err = h.handleCreate(a, s, tx)
		case *protocol.ConsumeStackRequestAction, *protocol.CraftResultsDeprecatedStackRequestAction:
			// Don't do anything with this.
		case *protocol.CraftDiscPressStackRequestAction:
			err = fmt.Errorf("disc press craft action %q is not supported", a.TrackSoundEventID)
		default:
			return fmt.Errorf("unhandled stack request action %#v", action)
		}
		if err != nil {
			err = fmt.Errorf("%T: %w", action, err)
			return
		}
	}
	return
}

// handleTake handles a Take stack request action.
func (h *ItemStackRequestHandler) handleTake(a *protocol.TakeStackRequestAction, s *Session, tx *world.Tx, c Controllable) error {
	return h.handleTransfer(a.Source, a.Destination, a.Count, s, tx, c)
}

// handlePlace handles a Place stack request action.
func (h *ItemStackRequestHandler) handlePlace(a *protocol.PlaceStackRequestAction, s *Session, tx *world.Tx, c Controllable) error {
	return h.handleTransfer(a.Source, a.Destination, a.Count, s, tx, c)
}

// handleTransfer handles the transferring of x count from a source slot to a destination slot.
func (h *ItemStackRequestHandler) handleTransfer(from, to protocol.StackRequestSlotInfo, count byte, s *Session, tx *world.Tx, c Controllable) error {
	if count == 0 {
		return fmt.Errorf("client tried transferring 0 items")
	}
	if err := h.verifySlots(s, tx, from, to); err != nil {
		return fmt.Errorf("source slot out of sync: %w", err)
	}
	source, destination, err := s.resolveDistinctSlots(from, to, tx)
	if err != nil {
		return err
	}
	i, _ := h.itemInSlot(from, s, tx)
	dest, _ := h.itemInSlot(to, s, tx)
	if !i.Comparable(dest) {
		return fmt.Errorf("client tried transferring %v to %v, but the stacks are incomparable", i, dest)
	}
	if i.Count() < int(count) {
		return fmt.Errorf("client tried subtracting %v from item count, but there are only %v", count, i.Count())
	}
	if (dest.Count()+int(count) > dest.MaxCount()) && !dest.Empty() {
		return fmt.Errorf("client tried adding %v to item count %v, but max is %v", count, dest.Count(), dest.MaxCount())
	}
	remaining, result := i.Grow(-int(count)), dest.Grow(int(count))
	if dest.Empty() {
		result = i.Grow(int(count) - i.Count())
	}
	if !source.canSet(remaining) || !destination.canSet(result) {
		return fmt.Errorf("client tried transferring %v to %v, but a slot does not accept its new item", i, dest)
	}
	if err := h.verifyNoPendingDrop(destination); err != nil {
		return err
	}

	ctx := event.C(inventory.Holder(c))
	_ = call(ctx, source.slot, i.Grow(int(count)-i.Count()), source.inv.Handler().HandleTake)
	err = call(ctx, destination.slot, i.Grow(int(count)-i.Count()), destination.inv.Handler().HandlePlace)
	if err != nil {
		return err
	}

	h.setItem(source, from, remaining)
	h.setItem(destination, to, result)
	h.collectRewards(s, source, tx, c)
	return nil
}

// handleSwap handles a Swap stack request action.
func (h *ItemStackRequestHandler) handleSwap(a *protocol.SwapStackRequestAction, s *Session, tx *world.Tx, c Controllable) error {
	if err := h.verifySlots(s, tx, a.Source, a.Destination); err != nil {
		return fmt.Errorf("slot out of sync: %w", err)
	}
	source, destination, err := s.resolveDistinctSlots(a.Source, a.Destination, tx)
	if err != nil {
		return err
	}
	i, _ := h.itemInSlot(a.Source, s, tx)
	dest, _ := h.itemInSlot(a.Destination, s, tx)
	if !source.canSet(dest) || !destination.canSet(i) {
		return fmt.Errorf("client tried swapping %v and %v, but a slot does not accept its new item", i, dest)
	}
	if err := h.verifyNoPendingDrop(source, destination); err != nil {
		return err
	}

	ctx := event.C(inventory.Holder(c))
	_ = call(ctx, source.slot, i, source.inv.Handler().HandleTake)
	_ = call(ctx, source.slot, dest, source.inv.Handler().HandlePlace)
	_ = call(ctx, destination.slot, dest, destination.inv.Handler().HandleTake)
	err = call(ctx, destination.slot, i, destination.inv.Handler().HandlePlace)
	if err != nil {
		return err
	}

	h.setItem(source, a.Source, dest)
	h.setItem(destination, a.Destination, i)
	h.collectRewards(s, source, tx, c)
	h.collectRewards(s, destination, tx, c)
	return nil
}

// collectRewards checks if the slot has rewards for the player, for example, experience rewards when smelting. If it
// does, it will drop the rewards at the player's location once the request is resolved.
func (h *ItemStackRequestHandler) collectRewards(s *Session, slot inventorySlot, tx *world.Tx, c Controllable) {
	if slot.inv != s.openedWindow.Load() || !s.containerOpened.Load() || slot.slot != slot.inv.Size()-1 {
		return
	}
	f, ok := tx.Block(*s.openedPos.Load()).(smelter)
	if !ok {
		return
	}
	h.onResolve(func() {
		for _, o := range entity.NewExperienceOrbs(entity.EyePosition(c), f.ResetExperience()) {
			tx.AddEntity(o)
		}
	})
}

// handleDestroy handles the destroying of an item by moving it into the creative inventory.
func (h *ItemStackRequestHandler) handleDestroy(a *protocol.DestroyStackRequestAction, s *Session, tx *world.Tx, c Controllable) error {
	if h.ignoreDestroy {
		return nil
	}
	if !c.GameMode().CreativeInventory() {
		return fmt.Errorf("can only destroy items in gamemode creative/spectator")
	}
	if err := h.verifySlot(a.Source, s, tx); err != nil {
		return fmt.Errorf("source slot out of sync: %w", err)
	}
	i, _ := h.itemInSlot(a.Source, s, tx)
	if i.Count() < int(a.Count) {
		return fmt.Errorf("client attempted to destroy %v items, but only %v present", a.Count, i.Count())
	}

	h.setItemInSlot(a.Source, i.Grow(-int(a.Count)), s, tx)
	return nil
}

// handleDrop handles the dropping of an item by moving it outside the inventory while having the
// inventory opened.
func (h *ItemStackRequestHandler) handleDrop(a *protocol.DropStackRequestAction, s *Session, tx *world.Tx, c Controllable) error {
	if a.Count == 0 {
		return fmt.Errorf("client attempted to drop 0 items")
	}
	if err := h.verifySlot(a.Source, s, tx); err != nil {
		return fmt.Errorf("source slot out of sync: %w", err)
	}
	source, err := s.resolveSlot(a.Source, tx)
	if err != nil {
		return err
	}
	i, _ := h.itemInSlot(a.Source, s, tx)
	if i.Count() < int(a.Count) {
		return fmt.Errorf("client attempted to drop %v items, but only %v present", a.Count, i.Count())
	}
	remaining, dropped := i.Grow(-int(a.Count)), i.Grow(int(a.Count)-i.Count())
	if !source.canSet(remaining) {
		return fmt.Errorf("client attempted to drop %v from a slot that cannot be changed", dropped)
	}

	if err := call(event.C(inventory.Holder(c)), source.slot, dropped, source.inv.Handler().HandleDrop); err != nil {
		return err
	}

	h.setItem(source, a.Source, remaining)
	h.pendingDrops[source] = struct{}{}
	h.onResolve(func() {
		// Handlers expect the item to still be in its slot while it is dropped, which also keeps it there if they cancel.
		current, _ := source.inv.Item(source.slot)
		if current.Empty() || current.Comparable(dropped) {
			h.setItem(source, a.Source, dropped.Grow(current.Count()))
			n := c.Drop(dropped)
			if current, _ = source.inv.Item(source.slot); n > 0 && current.Comparable(dropped) {
				h.setItem(source, a.Source, current.Grow(-n))
			}
		} else {
			c.Drop(dropped)
		}
	})
	return nil
}

// verifyNoPendingDrop returns an error if an earlier action in the request drops an item from any of the slots passed.
func (h *ItemStackRequestHandler) verifyNoPendingDrop(slots ...inventorySlot) error {
	for _, slot := range slots {
		if _, ok := h.pendingDrops[slot]; ok {
			return fmt.Errorf("client tried moving an item to slot %v after dropping from it", slot.slot)
		}
	}
	return nil
}

// handleMineBlock handles the action associated with a block being mined by the player. This seems to be a workaround
// by Mojang to deal with the durability changes client-side.
func (h *ItemStackRequestHandler) handleMineBlock(a *protocol.MineBlockStackRequestAction, s *Session, tx *world.Tx) error {
	slot := protocol.StackRequestSlotInfo{
		Container:      protocol.FullContainerName{ContainerID: protocol.ContainerInventory},
		Slot:           byte(a.HotbarSlot),
		StackNetworkID: a.StackNetworkID,
	}
	if err := h.verifySlot(slot, s, tx); err != nil {
		return err
	}

	// Update the slots through ItemStackResponses, don't actually do anything special with this action.
	i, _ := h.itemInSlot(slot, s, tx)
	h.setItemInSlot(slot, i, s, tx)
	return nil
}

// handleCreate handles the CreateStackRequestAction sent by the client when a recipe outputs more than one item. It
// contains a result slot, which should map to one of the output items. From there, the server should create the relevant
// output as usual.
func (h *ItemStackRequestHandler) handleCreate(a *protocol.CreateStackRequestAction, s *Session, tx *world.Tx) error {
	slot := int(a.ResultsSlot)
	if slot >= len(h.pendingResults) {
		return fmt.Errorf("invalid pending result slot: %v", a.ResultsSlot)
	}

	res := h.pendingResults[slot]
	if res.Empty() {
		return fmt.Errorf("tried duplicating created result: %v", slot)
	}
	if err := h.verifyNoPendingDrop(inventorySlot{inv: s.ui, slot: craftingResult}); err != nil {
		return err
	}
	h.pendingResults[slot] = item.Stack{}

	h.setItemInSlot(protocol.StackRequestSlotInfo{
		Container: protocol.FullContainerName{ContainerID: protocol.ContainerCreatedOutput},
		Slot:      craftingResult,
	}, res, s, tx)
	return nil
}

// defaultCreation represents the CreateStackRequestAction used for single-result crafts.
var defaultCreation = &protocol.CreateStackRequestAction{}

// createResults creates a new craft result and adds it to the list of pending craft results.
func (h *ItemStackRequestHandler) createResults(s *Session, tx *world.Tx, result ...item.Stack) error {
	h.pendingResults = append(h.pendingResults, result...)
	if len(result) > 1 {
		// With multiple results, the client notifies the server on when to create the results.
		return nil
	}
	return h.handleCreate(defaultCreation, s, tx)
}

// verifySlots verifies a list of slots passed.
func (h *ItemStackRequestHandler) verifySlots(s *Session, tx *world.Tx, slots ...protocol.StackRequestSlotInfo) error {
	for _, slot := range slots {
		if err := h.verifySlot(slot, s, tx); err != nil {
			return err
		}
	}
	return nil
}

// verifySlot checks if the slot passed by the client is the same as that expected by the server.
func (h *ItemStackRequestHandler) verifySlot(slot protocol.StackRequestSlotInfo, s *Session, tx *world.Tx) error {
	if err := h.tryAcknowledgeChanges(s, tx, slot); err != nil {
		return err
	}
	if len(h.responseChanges) > 256 {
		return fmt.Errorf("too many unacknowledged request slot changes")
	}
	i, err := h.itemInSlot(slot, s, tx)
	if err != nil {
		return err
	}
	clientID, err := h.resolveID(slot, s, tx)
	if err != nil {
		return err
	}
	// The client seems to send negative stack network IDs for predictions, which we can ignore. We'll simply
	// override this network ID later.
	if id := item_id(i); id != clientID {
		return fmt.Errorf("stack ID mismatch: client expected %v, but server had %v", clientID, id)
	}
	return nil
}

// resolveID resolves the stack network ID in the slot passed. If it is negative, it points to an earlier
// request, in which case it will look it up in the changes of an earlier response to a request to find the
// actual stack network ID in the slot. If it is positive, the ID will be returned again.
func (h *ItemStackRequestHandler) resolveID(slot protocol.StackRequestSlotInfo, s *Session, tx *world.Tx) (int32, error) {
	if slot.StackNetworkID >= 0 {
		return slot.StackNetworkID, nil
	}
	changes, ok := h.responseChanges[slot.StackNetworkID]
	if !ok {
		return 0, fmt.Errorf("slot pointed to stack request %v, but request could not be found", slot.StackNetworkID)
	}
	resolved, err := s.resolveSlot(slot, tx)
	if err != nil {
		return 0, err
	}
	actual, ok := changes[resolved]
	if !ok {
		return 0, fmt.Errorf("slot pointed to stack request %v with container %v and slot %v, but that slot was not changed in the request", slot.StackNetworkID, slot.Container.ContainerID, slot.Slot)
	}
	return actual.id, nil
}

// tryAcknowledgeChanges iterates through all cached response changes and checks if the stack request slot
// info passed from the client has the right stack network ID in any of the stored slots. If this is the case,
// that entry is removed, so that the maps are cleaned up eventually.
func (h *ItemStackRequestHandler) tryAcknowledgeChanges(s *Session, tx *world.Tx, slot protocol.StackRequestSlotInfo) error {
	resolved, err := s.resolveSlot(slot, tx)
	if err != nil {
		return err
	}

	for requestID, changes := range h.responseChanges {
		for changed, val := range changes {
			if (changed == resolved && slot.StackNetworkID >= 0) || h.current.Sub(val.timestamp) > time.Second*5 {
				delete(changes, changed)
			}
		}
		if len(changes) == 0 {
			delete(h.responseChanges, requestID)
		}
	}
	return nil
}

// itemInSlot looks for the item in the slot as indicated by the slot info passed.
func (h *ItemStackRequestHandler) itemInSlot(slot protocol.StackRequestSlotInfo, s *Session, tx *world.Tx) (item.Stack, error) {
	resolved, err := s.resolveSlot(slot, tx)
	if err != nil {
		return item.Stack{}, err
	}
	return resolved.inv.Item(resolved.slot)
}

// setItemInSlot sets an item stack in the slot of a container present in the slot info.
func (h *ItemStackRequestHandler) setItemInSlot(slot protocol.StackRequestSlotInfo, i item.Stack, s *Session, tx *world.Tx) {
	resolved, _ := s.resolveSlot(slot, tx)
	h.setItem(resolved, slot, i)
}

// setItem sets an item stack in a slot and tracks the change. The slot info passed is that with which the client referred
// to the slot.
func (h *ItemStackRequestHandler) setItem(slot inventorySlot, info protocol.StackRequestSlotInfo, i item.Stack) {
	change, ok := h.changes[slot]
	if !ok {
		// Only the first change holds the item to revert to: Later ones would see that of an earlier action.
		before, _ := slot.inv.Item(slot.slot)
		change = changeInfo{before: before, slots: map[byte]byte{}}
		h.changes[slot] = change
	}
	change.slots[info.Container.ContainerID] = info.Slot

	_ = slot.inv.SetItem(slot.slot, i)

	if h.responseChanges[h.currentRequest] == nil {
		h.responseChanges[h.currentRequest] = map[inventorySlot]responseChange{}
	}
	h.responseChanges[h.currentRequest][slot] = responseChange{
		id:        item_id(i),
		timestamp: h.current,
	}
}

// onResolve runs f once all actions of the current request were handled successfully. f does not run if the request is
// rejected.
func (h *ItemStackRequestHandler) onResolve(f func()) {
	h.pendingEffects = append(h.pendingEffects, f)
}

// spendLevels deducts experience levels from the player once the request is resolved, returning an error if the player
// does not have enough left after what earlier actions spent.
func (h *ItemStackRequestHandler) spendLevels(levels int, c Controllable) error {
	if c.ExperienceLevel() < h.levelsSpent+levels {
		return fmt.Errorf("not enough experience")
	}
	h.levelsSpent += levels
	return nil
}

// resolve resolves the request with the ID passed. If an error is returned, nothing was done and the request must be
// rejected.
func (h *ItemStackRequestHandler) resolve(id int32, s *Session, c Controllable) error {
	if h.levelsSpent > 0 {
		// Event handlers called since the levels were spent may have changed the level of the player.
		if c.ExperienceLevel() < h.levelsSpent && !c.GameMode().CreativeInventory() {
			return fmt.Errorf("not enough experience")
		}
		c.SetExperienceLevel(max(0, c.ExperienceLevel()-h.levelsSpent))
	}
	// Dropping an item changes its slot, so these must run before responding.
	for _, f := range h.pendingEffects {
		f()
	}

	slots := make(map[byte][]protocol.StackResponseSlotInfo)
	for changed, change := range h.changes {
		i, _ := changed.inv.Item(changed.slot)
		for container, slot := range change.slots {
			slots[container] = append(slots[container], protocol.StackResponseSlotInfo{
				Slot:                 slot,
				HotbarSlot:           slot,
				Count:                byte(i.Count()),
				StackNetworkID:       item_id(i),
				DurabilityCorrection: int32(i.MaxDurability() - i.Durability()),
			})
		}
	}
	info := make([]protocol.StackResponseContainerInfo, 0, len(slots))
	for container, slotInfo := range slots {
		info = append(info, protocol.StackResponseContainerInfo{
			Container: protocol.FullContainerName{ContainerID: container},
			SlotInfo:  slotInfo,
		})
	}
	s.writePacket(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{
		Status:        protocol.ItemStackResponseStatusOK,
		RequestID:     id,
		ContainerInfo: info,
	}}})
	h.reset()
	return nil
}

// reject rejects the item stack request sent by the client so that it is reverted client-side.
func (h *ItemStackRequestHandler) reject(id int32, s *Session) {
	s.writePacket(&packet.ItemStackResponse{
		Responses: []protocol.ItemStackResponse{{
			Status:    protocol.ItemStackResponseStatusError,
			RequestID: id,
		}},
	})

	// Revert changes that we already made for valid actions.
	for changed, change := range h.changes {
		_ = changed.inv.SetItem(changed.slot, change.before)
	}
	delete(h.responseChanges, id)
	h.reset()
}

// reset clears all state kept for the duration of a single request.
func (h *ItemStackRequestHandler) reset() {
	h.changes, h.pendingDrops = map[inventorySlot]changeInfo{}, map[inventorySlot]struct{}{}
	h.pendingResults, h.pendingEffects = nil, nil
	h.ignoreDestroy, h.levelsSpent = false, 0
}

// call uses an event.Context, slot and item.Stack to call the event handler function passed. An error is returned if
// the event.Context was cancelled either before or after the call.
func call(ctx *inventory.Context, slot int, it item.Stack, f func(ctx *inventory.Context, slot int, it item.Stack)) error {
	if ctx.Cancelled() {
		return fmt.Errorf("action was cancelled")
	}
	f(ctx, slot, it)
	if ctx.Cancelled() {
		return fmt.Errorf("action was cancelled")
	}
	return nil
}
