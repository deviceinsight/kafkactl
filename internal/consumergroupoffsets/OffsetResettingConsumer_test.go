package consumergroupoffsets

import (
	"testing"

	"github.com/IBM/sarama"
)

func TestGetPartitionOffsetsReturnsFailedDatetimeLookup(t *testing.T) {

	broker := sarama.NewMockBroker(t, 1)
	defer broker.Close()

	offsets := sarama.NewMockOffsetResponse(t).
		SetOffset("topic", 0, sarama.OffsetOldest, 0).
		SetOffset("topic", 0, sarama.OffsetNewest, 5)
	failedLookup := &sarama.OffsetResponse{Version: 3, Blocks: map[string]map[int32]*sarama.OffsetResponseBlock{
		"topic": {0: {Err: sarama.ErrNotLeaderForPartition}},
	}}
	broker.SetHandlerByMap(map[string]sarama.MockResponse{
		"MetadataRequest": sarama.NewMockMetadataResponse(t).
			SetBroker(broker.Addr(), broker.BrokerID()).
			SetLeader("topic", 0, broker.BrokerID()),
		// oldest and newest succeed, the lookup by time and its retry fail
		"OffsetRequest": sarama.NewMockSequence(offsets, offsets, failedLookup),
	})

	config := sarama.NewConfig()
	config.Version = sarama.V2_0_0_0
	config.ApiVersionsRequest = false
	client, err := sarama.NewClient([]string{broker.Addr()}, config)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	flags := ResetConsumerGroupOffsetFlags{ToDatetime: "1000", Offset: -1, NewestOffset: true}

	if result, err := getPartitionOffsets(&client, "topic", 0, flags); err == nil {
		t.Fatalf("expected the lookup error, got target offset %d", result.TargetOffset)
	}
}
