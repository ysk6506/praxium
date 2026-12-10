package kafkasource

import (
	"context"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// watchEnds asks the brokers for the ends of the partitions the consumer holds, so that the lag is known when nothing is read (the buffer is full, the topic is
// quiet) and not only when a batch comes.
func (c *consumer) watchEnds(ctx context.Context, cl *kgo.Client) {
	t := time.NewTicker(c.cfg.lagEvery())
	defer t.Stop()
	for {
		c.askEnds(ctx, cl)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (c *consumer) askEnds(ctx context.Context, cl *kgo.Client) {
	held := c.heldPartitions()
	if len(held) == 0 {
		return
	}
	ends, ok := listOffsets(ctx, cl, held, -1)
	if !ok {
		return
	}
	unknown := c.takeEnds(ends, cl.CommittedOffsets())
	c.fillStarts(ctx, cl, unknown, ends)
	c.recordLag()
}

func (c *consumer) heldPartitions() []tp {
	c.mu.Lock()
	defer c.mu.Unlock()
	held := make([]tp, 0, len(c.assigned))
	for k := range c.assigned {
		held = append(held, k)
	}
	return held
}

// takeEnds keeps the ends the broker told, and moves a position up to what the group has committed. It gives the partitions that have no position yet.
func (c *consumer) takeEnds(ends map[tp]int64, committed map[string]map[int32]kgo.EpochOffset) []tp {
	c.mu.Lock()
	defer c.mu.Unlock()
	var unknown []tp
	for k, e := range ends {
		c.end[k] = e
		if o, has := committed[k.topic][k.part]; has && o.Offset >= 0 {
			if o.Offset > c.pos[k] {
				c.pos[k] = o.Offset
			}
		} else if _, has := c.pos[k]; !has {
			unknown = append(unknown, k)
		}
	}
	return unknown
}

// fillStarts gives a partition with no position the place the definition says it starts at: the end of the log, or its beginning.
func (c *consumer) fillStarts(ctx context.Context, cl *kgo.Client, unknown []tp, ends map[tp]int64) {
	if len(unknown) == 0 {
		return
	}
	at := ends
	if c.src.Kafka.StartOrDefault() != ingest.KafkaStartLatest {
		begins, ok := listOffsets(ctx, cl, unknown, -2)
		if !ok {
			return
		}
		at = begins
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, k := range unknown {
		if _, has := c.pos[k]; !has {
			if v, ok := at[k]; ok {
				c.pos[k] = v
			}
		}
	}
}

// recordLag puts the lag of each dataset at this look into the window of the minute.
func (c *consumer) recordLag() {
	c.mu.Lock()
	defer c.mu.Unlock()
	lag := map[string]int64{}
	for k, e := range c.end {
		if p, has := c.pos[k]; has {
			lag[c.byTopic[k.topic].ID] += max(0, e-p)
		}
	}
	c.window(c.now()).Lag = lag
}

// listOffsets asks for one offset of each partition: the end (-1) or the beginning (-2).
func listOffsets(ctx context.Context, cl *kgo.Client, ps []tp, ts int64) (map[tp]int64, bool) {
	req := kmsg.NewPtrListOffsetsRequest()
	req.ReplicaID = -1
	by := map[string][]int32{}
	for _, k := range ps {
		by[k.topic] = append(by[k.topic], k.part)
	}
	for t, parts := range by {
		rt := kmsg.NewListOffsetsRequestTopic()
		rt.Topic = t
		for _, p := range parts {
			rp := kmsg.NewListOffsetsRequestTopicPartition()
			rp.Partition = p
			rp.Timestamp = ts
			rp.CurrentLeaderEpoch = -1
			rt.Partitions = append(rt.Partitions, rp)
		}
		req.Topics = append(req.Topics, rt)
	}
	rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := req.RequestWith(rctx, cl)
	if err != nil {
		return nil, false
	}
	out := map[tp]int64{}
	for _, t := range resp.Topics {
		for _, p := range t.Partitions {
			if p.ErrorCode == 0 {
				out[tp{t.Topic, p.Partition}] = p.Offset
			}
		}
	}
	return out, true
}
