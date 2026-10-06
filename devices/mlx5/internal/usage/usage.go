// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package usage indexes live references. The caller serializes all operations.
package usage

// Index associates each source with one target and answers target usage queries.
// Set replaces a source's reference; Remove is idempotent. Zero is a valid key.
type Index[S comparable, T comparable] interface {
	Set(S, T)
	Remove(S)
	Active(T) bool
}

type index[S comparable, T comparable] struct {
	sources map[S]T
	counts  map[T]uint64
}

func New[S comparable, T comparable]() Index[S, T] {
	return &index[S, T]{sources: make(map[S]T), counts: make(map[T]uint64)}
}
func (i *index[S, T]) Set(source S, target T) {
	if old, ok := i.sources[source]; ok && old == target {
		return
	}
	i.Remove(source)
	i.sources[source] = target
	i.counts[target]++
}
func (i *index[S, T]) Remove(source S) {
	target, ok := i.sources[source]
	if !ok {
		return
	}
	delete(i.sources, source)
	if i.counts[target] == 1 {
		delete(i.counts, target)
	} else {
		i.counts[target]--
	}
}
func (i *index[S, T]) Active(target T) bool { return i.counts[target] != 0 }
