package producer

import (
	"strings"
	"testing"
)

func TestParsePartitionerNamesPartitionerFromConfig(t *testing.T) {
	// a partitioner set in the context config reaches parsePartitioner with an empty --partitioner flag
	_, err := parsePartitioner("murmur", Flags{Partition: -1})
	if err == nil || !strings.Contains(err.Error(), "partitioner murmur not supported") {
		t.Fatalf("expected the error to name the partitioner, got %v", err)
	}
}
