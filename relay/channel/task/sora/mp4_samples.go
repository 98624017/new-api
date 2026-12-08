package sora

import (
	"encoding/binary"
	"sort"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

// 顶层 mdat 有效载荷在文件中的半开区间，按出现顺序排列。
type mp4MediaRange struct {
	start, end uint64
}

type mp4ChunkIndex struct {
	mapping, offsets []byte
	offsetWidth      int
}

type mp4SampleSizes struct {
	count     uint64
	fixedSize uint32
	bits      uint8
	entries   []byte
}

func sampleTableSeconds(table mp4Boxes, scale uint32, media []mp4MediaRange) (float64, error) {
	var timing []byte
	var sizes mp4SampleSizes
	var chunks mp4ChunkIndex
	for len(table) > 0 {
		box, payload, err := table.next()
		if err != nil {
			return 0, err
		}
		kind := string(box.kind[:])
		switch kind {
		case "stts":
			if timing != nil {
				return 0, errUnverifiedVideoTiming
			}
			timing, err = mp4TableEntries(payload, 8)
		case "stsz", "stz2":
			if sizes.count != 0 {
				return 0, errUnverifiedVideoTiming
			}
			sizes, err = readSampleSizes(kind, payload)
		case "stsc":
			if chunks.mapping != nil {
				return 0, errUnverifiedVideoTiming
			}
			chunks.mapping, err = mp4TableEntries(payload, 12)
		case "stco", "co64":
			if chunks.offsets != nil {
				return 0, errUnverifiedVideoTiming
			}
			chunks.offsetWidth = 4
			if kind == "co64" {
				chunks.offsetWidth = 8
			}
			chunks.offsets, err = mp4TableEntries(payload, chunks.offsetWidth)
		}
		if err != nil {
			return 0, err
		}
	}
	// 按连续的相同采样间隔累计，恒定帧率视频只需处理一项。
	var ticks uint64
	remaining := sizes.count
	limit := uint64(scale) * relaycommon.MaxTaskDurationSeconds
	for len(timing) > 0 {
		count := uint64(binary.BigEndian.Uint32(timing[:4]))
		delta := uint64(binary.BigEndian.Uint32(timing[4:8]))
		run := count * delta
		if count == 0 || delta == 0 || count > remaining {
			return 0, errUnverifiedVideoTiming
		}
		if run > limit-ticks {
			return 0, errReferenceVideoTooLong
		}
		remaining -= count
		ticks += run
		timing = timing[8:]
	}
	if ticks == 0 || remaining != 0 || !chunks.coversSamples(sizes, media) {
		return 0, errUnverifiedVideoTiming
	}
	return float64(ticks) / float64(scale), nil
}

// stts、stsc、stco 和 co64 都按固定宽度存放条目。
func mp4TableEntries(payload []byte, width int) ([]byte, error) {
	if len(payload) <= 8 || payload[0] != 0 || uint64(binary.BigEndian.Uint32(payload[4:8]))*uint64(width) != uint64(len(payload)-8) {
		return nil, errUnverifiedVideoTiming
	}
	return payload[8:], nil
}

func readSampleSizes(kind string, payload []byte) (mp4SampleSizes, error) {
	if len(payload) < 12 || payload[0] != 0 {
		return mp4SampleSizes{}, errUnverifiedVideoTiming
	}
	sizes := mp4SampleSizes{count: uint64(binary.BigEndian.Uint32(payload[8:12])), entries: payload[12:]}
	if kind == "stz2" {
		sizes.bits = payload[7]
		if sizes.bits != 4 && sizes.bits != 8 && sizes.bits != 16 {
			return mp4SampleSizes{}, errUnverifiedVideoTiming
		}
	} else {
		sizes.fixedSize = binary.BigEndian.Uint32(payload[4:8])
		if sizes.fixedSize == 0 {
			sizes.bits = 32
		}
	}
	if sizes.count == 0 || (sizes.count*uint64(sizes.bits)+7)/8 != uint64(len(sizes.entries)) {
		return mp4SampleSizes{}, errUnverifiedVideoTiming
	}
	return sizes, nil
}

func (sizes mp4SampleSizes) chunkBytes(first, count uint64) uint64 {
	if sizes.fixedSize != 0 {
		return count * uint64(sizes.fixedSize)
	}
	var length uint64
	for i := first; i < first+count; i++ {
		switch sizes.bits {
		case 4:
			pair := sizes.entries[i/2]
			if i%2 == 0 {
				length += uint64(pair >> 4)
			} else {
				length += uint64(pair & 0xf)
			}
		case 8:
			length += uint64(sizes.entries[i])
		case 16:
			length += uint64(binary.BigEndian.Uint16(sizes.entries[i*2:]))
		case 32:
			length += uint64(binary.BigEndian.Uint32(sizes.entries[i*4:]))
		}
	}
	return length
}

func (chunks mp4ChunkIndex) coversSamples(sizes mp4SampleSizes, media []mp4MediaRange) bool {
	if len(chunks.mapping) == 0 || len(chunks.offsets) == 0 || len(media) == 0 || binary.BigEndian.Uint32(chunks.mapping) != 1 {
		return false
	}
	// stsc 从第 1 块开始。每条映射一直沿用到下一条的 first_chunk。
	var sample, samplesPerChunk uint64
	var hasData bool
	for chunk := uint64(1); len(chunks.offsets) > 0; chunk++ {
		if len(chunks.mapping) > 0 && uint64(binary.BigEndian.Uint32(chunks.mapping)) == chunk {
			samplesPerChunk = uint64(binary.BigEndian.Uint32(chunks.mapping[4:8]))
			if samplesPerChunk == 0 || binary.BigEndian.Uint32(chunks.mapping[8:12]) == 0 {
				return false
			}
			chunks.mapping = chunks.mapping[12:]
		}
		if samplesPerChunk > sizes.count-sample {
			return false
		}
		var offset uint64
		if chunks.offsetWidth == 8 {
			offset = binary.BigEndian.Uint64(chunks.offsets)
		} else {
			offset = uint64(binary.BigEndian.Uint32(chunks.offsets))
		}
		length := sizes.chunkBytes(sample, samplesPerChunk)
		i := sort.Search(len(media), func(i int) bool { return media[i].end >= offset })
		if i == len(media) || offset < media[i].start || length > media[i].end-offset {
			return false
		}
		hasData = hasData || length > 0
		sample += samplesPerChunk
		chunks.offsets = chunks.offsets[chunks.offsetWidth:]
	}
	return hasData && sample == sizes.count && len(chunks.mapping) == 0
}
