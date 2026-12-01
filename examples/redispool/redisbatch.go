package redispool

import (
	"fmt"
	"reflect"
)

type batchTarget struct {
	client IClient
	class  uint32
	name   string
}

type valueBatch struct {
	batchTarget
	values []*Value
	keys   []string
	writes []any
}

type batchPlan struct {
	byTarget map[batchTarget]*valueBatch
	ordered  []*valueBatch
}

func (p *batchPlan) target(value *Value) (*valueBatch, string, error) {
	if value == nil || value.Client() == nil || value.Message == nil {
		return nil, "", fmt.Errorf("redispool: batch requires a value, client and message")
	}
	target := batchTarget{client: value.Client(), class: value.Type()}
	var arg string
	switch target.class {
	case STRING:
		target.name, arg = value.Field(), value.Key()
	case HASH:
		target.name, arg = value.Key(), value.Field()
	default:
		return nil, "", fmt.Errorf("redispool: unsupported batch value type %d", target.class)
	}

	// Custom clients that cannot be compared get their own batch. An ID alone
	// cannot distinguish separate clients connected to different servers.
	if !reflect.ValueOf(target.client).Comparable() {
		b := &valueBatch{batchTarget: target}
		p.ordered = append(p.ordered, b)
		return b, arg, nil
	}
	b := p.byTarget[target]
	if b == nil {
		b = &valueBatch{batchTarget: target}
		p.byTarget[target] = b
		p.ordered = append(p.ordered, b)
	}
	return b, arg, nil
}

// Load retrieves values and decodes replies in each command's argument order.
func Load(values ...*Value) error {
	plan := batchPlan{byTarget: make(map[batchTarget]*valueBatch)}
	for _, value := range values {
		b, key, err := plan.target(value)
		if err != nil {
			return err
		}
		b.keys = append(b.keys, key)
		b.values = append(b.values, value)
	}
	for _, b := range plan.ordered {
		var replies []any
		var err error
		if b.class == HASH {
			replies, err = b.client.HMGet(b.name, b.keys...)
		} else {
			replies, err = b.client.MGet(b.keys...)
		}
		if err != nil {
			return err
		}
		if len(replies) != len(b.values) {
			return fmt.Errorf("redispool: batch returned %d results for %d values", len(replies), len(b.values))
		}
		for i, reply := range replies {
			if err := b.values[i].UnmarshalVT(replyBytes(reply)); err != nil {
				return err
			}
		}
	}
	return nil
}

func replyBytes(reply any) []byte {
	switch value := reply.(type) {
	case []byte:
		return value
	case string:
		if value != "" {
			return []byte(value)
		}
	}
	return nil
}

// Save writes changed values without resetting their change markers.
func Save(values ...*Value) error {
	return save(values, true)
}

// SaveDirectly writes every supplied value regardless of its change marker.
func SaveDirectly(values ...*Value) error {
	return save(values, false)
}

func save(values []*Value, changedOnly bool) error {
	plan := batchPlan{byTarget: make(map[batchTarget]*valueBatch)}
	for _, value := range values {
		if changedOnly && value != nil && !value.IsChanged() {
			continue
		}
		b, key, err := plan.target(value)
		if err != nil {
			return err
		}
		payload, err := value.MarshalVT()
		if err != nil {
			return err
		}
		b.writes = append(b.writes, key, string(payload))
	}
	// Redis commands apply independently; a later error cannot undo an earlier write.
	for _, b := range plan.ordered {
		var err error
		if b.class == HASH {
			err = b.client.HMSet(b.name, b.writes...)
		} else {
			err = b.client.MSet(b.writes...)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
