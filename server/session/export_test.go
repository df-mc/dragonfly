package session

// ChunksDirty reports whether the next background tick will send chunks.
func (s *Session) ChunksDirty() bool { return s.chunksDirty.Load() }
