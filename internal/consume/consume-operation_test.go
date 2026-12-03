package consume

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/IBM/sarama"
	"github.com/deviceinsight/kafkactl/v5/internal"
	"github.com/deviceinsight/kafkactl/v5/internal/output"
	"github.com/gobwas/glob"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type failingDeserializer struct{}

func (d *failingDeserializer) CanDeserializeKey(*sarama.ConsumerMessage, Flags) bool   { return true }
func (d *failingDeserializer) CanDeserializeValue(*sarama.ConsumerMessage, Flags) bool { return true }

func (d *failingDeserializer) DeserializeKey(msg *sarama.ConsumerMessage) (*DeserializedData, error) {
	return &DeserializedData{data: msg.Key}, nil
}

func (d *failingDeserializer) DeserializeValue(msg *sarama.ConsumerMessage) (*DeserializedData, error) {
	switch string(msg.Value) {
	case "bad":
		return nil, &DeserializationError{errors.New("boom")}
	case "config-error":
		return nil, errors.New("type not found")
	}
	return &DeserializedData{data: msg.Value}, nil
}

func captureStreams(t *testing.T) (out, errOut *bytes.Buffer) {
	t.Helper()
	out = new(bytes.Buffer)
	errOut = new(bytes.Buffer)
	previous := output.IoStreams
	output.IoStreams = output.IOStreams{Out: out, ErrOut: errOut, DebugOut: io.Discard}
	t.Cleanup(func() { output.IoStreams = previous })
	return out, errOut
}

func drain(t *testing.T, flags Flags, values ...string) (out, errOut *bytes.Buffer, err error) {
	t.Helper()

	out, errOut = captureStreams(t)

	filter, ferr := NewMessageFilter("", "", nil)
	if ferr != nil {
		t.Fatalf("failed to create filter: %v", ferr)
	}

	messages := make(chan *sarama.ConsumerMessage, len(values))
	for i, v := range values {
		messages <- &sarama.ConsumerMessage{Partition: 0, Offset: int64(i), Value: []byte(v)}
	}
	close(messages)

	stopConsumers := make(chan bool, 1)
	chain := MessageDeserializerChain{&failingDeserializer{}}

	group := deserializeMessages(context.Background(), flags, messages, stopConsumers, chain, filter)
	return out, errOut, group.Wait()
}

func TestDeserializeMessages_IgnoreErrorsSkipsBadMessage(t *testing.T) {
	out, errOut, err := drain(t, Flags{IgnoreErrors: true}, "one", "bad", "three")
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	stdout := out.String()
	if !strings.Contains(stdout, "one") || !strings.Contains(stdout, "three") {
		t.Fatalf("expected good messages to be printed, got: %q", stdout)
	}
	if strings.Contains(stdout, "bad") {
		t.Fatalf("did not expect the failing message to be printed, got: %q", stdout)
	}
	if warning := errOut.String(); !strings.Contains(warning, "skipping message on partition 0 at offset 1") {
		t.Fatalf("expected a skip warning for the failing message, got: %q", warning)
	}
}

func TestDeserializeMessages_WithoutIgnoreErrorsAborts(t *testing.T) {
	_, _, err := drain(t, Flags{IgnoreErrors: false}, "one", "bad", "three")
	if err == nil {
		t.Fatal("expected an error to abort consumption")
	}
	if !isDeserializationError(err) {
		t.Fatalf("expected a deserialization error, got: %v", err)
	}
}

func TestDeserializeMessages_IgnoreErrorsStillAbortsOnNonDecodeError(t *testing.T) {
	_, _, err := drain(t, Flags{IgnoreErrors: true}, "one", "config-error", "three")
	if err == nil || isDeserializationError(err) {
		t.Fatalf("expected a non-deserialization error to abort, got: %v", err)
	}
}

func TestDeserializeMessages_SkippedMessagesDoNotCountTowardMaxMessages(t *testing.T) {
	out, _, err := drain(t, Flags{IgnoreErrors: true, MaxMessages: 2}, "one", "bad", "three", "four")
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if stdout := out.String(); !strings.Contains(stdout, "three") || strings.Contains(stdout, "four") {
		t.Fatalf("expected exactly the first two good messages, got: %q", stdout)
	}
}

func TestProtobufDeserializer_ClassifiesErrors(t *testing.T) {
	descriptor := (&timestamppb.Timestamp{}).ProtoReflect().Descriptor()

	_, err := (&ProtobufMessageDeserializer{valueDescriptor: descriptor}).
		DeserializeValue(&sarama.ConsumerMessage{Value: []byte{0xff}})
	if !isDeserializationError(err) {
		t.Fatalf("expected an invalid payload to be a deserialization error, got: %v", err)
	}

	_, err = (&ProtobufMessageDeserializer{valueType: "Typo"}).
		DeserializeValue(&sarama.ConsumerMessage{Value: []byte{0x08, 0x01}})
	if err == nil || isDeserializationError(err) {
		t.Fatalf("expected an unknown message type not to be a deserialization error, got: %v", err)
	}
}

func TestIsDeserializationError(t *testing.T) {
	t.Parallel()

	if isDeserializationError(errors.New("plain")) {
		t.Fatal("a plain error must not be classified as a deserialization error")
	}

	inner := errors.New("bad payload")
	deser := &DeserializationError{inner}
	if !isDeserializationError(deser) {
		t.Fatal("a DeserializationError must be classified as one")
	}
	if got := deser.Error(); got != "bad payload" {
		t.Fatalf("unexpected error message: %q", got)
	}
	if !errors.Is(deser, inner) {
		t.Fatal("DeserializationError must unwrap to its cause")
	}
}

func chainTypes(t *testing.T, chain MessageDeserializerChain) []string {
	t.Helper()
	names := make([]string, 0, len(chain))
	for _, d := range chain {
		names = append(names, fmt.Sprintf("%T", d))
	}
	return names
}

// unframed avro frequently starts with a 0x00 byte (a null union or a zero varint) followed by
// bytes that form a valid schema id, which AvroMessageDeserializer's wire-format heuristic would
// then claim. An explicitly requested schema must therefore be tried first.
func TestCreateDeserializerChain_AvroFileDeserializerPrecedesRegistry(t *testing.T) {
	t.Parallel()

	registry := &internal.CachingSchemaRegistry{}

	for name, flags := range map[string]Flags{
		"schema file":   {AvroSchemaFile: writeTestSchemaFile(t)},
		"schema header": {AvroSchemaHeader: "ce_dataschema"},
	} {
		chain, err := createDeserializerChain("topic", flags, internal.ClientContext{}, registry)
		if err != nil {
			t.Fatalf("%s: failed to create chain: %v", name, err)
		}

		types := chainTypes(t, chain)
		if len(types) == 0 || types[0] != "*consume.AvroFileMessageDeserializer" {
			t.Errorf("%s: expected the avro file deserializer first, got %v", name, types)
		}
	}
}

func TestCreateDeserializerChain_WithoutAvroFlags(t *testing.T) {
	t.Parallel()

	chain, err := createDeserializerChain("topic", Flags{}, internal.ClientContext{}, &internal.CachingSchemaRegistry{})
	if err != nil {
		t.Fatalf("failed to create chain: %v", err)
	}

	for _, name := range chainTypes(t, chain) {
		if name == "*consume.AvroFileMessageDeserializer" {
			t.Fatal("did not expect an avro file deserializer without --avro-schema-file/--avro-schema-header")
		}
	}
}

func TestKeyPartitionMatchesJavaClient(t *testing.T) {
	t.Parallel()

	// Utils.murmur2 of the Java client hashes "21" to -973932308 and "foobar" to -790332482.
	for key, expected := range map[string]int32{"21": 340, "foobar": 166} {
		partition, err := keyPartition("topic", key, "murmur2", 1000)
		if err != nil {
			t.Fatalf("unexpected error for key %q: %v", key, err)
		}
		if partition != expected {
			t.Fatalf("expected key %q in partition %d, got %d", key, expected, partition)
		}
	}
}

func TestKeyPartitionRejectsPartitionersNotDerivedFromKey(t *testing.T) {
	t.Parallel()

	for _, partitioner := range []string{"random", "manual"} {
		if _, err := keyPartition("topic", "key", partitioner, 4); err == nil {
			t.Fatalf("expected an error for partitioner %q", partitioner)
		}
	}
}

func TestPartitionerKey(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		flags   Flags
		wantKey string
		wantErr string
	}{
		{name: "without partitioner", flags: Flags{FilterKey: "user-*"}},
		{name: "with key", flags: Flags{Partitioner: "murmur2", FilterKey: "user-1"}, wantKey: "user-1"},
		{name: "with escaped glob characters", flags: Flags{Partitioner: "murmur2", FilterKey: `user\*1\?\[a\]\\`}, wantKey: `user*1?[a]\`},
		{name: "with escaped json key", flags: Flags{Partitioner: "murmur2", FilterKey: `\{"id":1\}`}, wantKey: `{"id":1}`},
		{name: "with comma", flags: Flags{Partitioner: "murmur2", FilterKey: "user,admin"}, wantKey: "user,admin"},
		{name: "without key", flags: Flags{Partitioner: "murmur2"}, wantErr: "requires --filter-key"},
		{name: "with glob pattern", flags: Flags{Partitioner: "murmur2", FilterKey: "user-*"}, wantErr: "not a glob pattern"},
		{name: "with unescaped json key", flags: Flags{Partitioner: "murmur2", FilterKey: `{"id":1}`}, wantErr: "not a glob pattern"},
		{name: "with invalid glob pattern", flags: Flags{Partitioner: "murmur2", FilterKey: "user-["}, wantErr: "invalid glob pattern"},
		{name: "with key proto type", flags: Flags{Partitioner: "murmur2", FilterKey: "user-1", KeyProtoType: "Key"}, wantErr: "--key-proto-type and --partitioner"},
		{name: "with group", flags: Flags{Partitioner: "murmur2", FilterKey: "user-1", Group: "group"}, wantErr: "--group and --partitioner"},
		{name: "with partitions", flags: Flags{Partitioner: "murmur2", FilterKey: "user-1", Partitions: []int{1}}, wantErr: "--partitions and --partitioner"},
		{name: "with partitioner not derived from key", flags: Flags{Partitioner: "random", FilterKey: "user-1"}, wantErr: "partitioner random does not derive the partition from the key. One of: murmur2|hash|hash-ref"},
		{name: "with unknown partitioner", flags: Flags{Partitioner: "murmur", FilterKey: "user-1"}, wantErr: "partitioner murmur not supported. One of: murmur2|hash|hash-ref"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			key, err := partitionerKey(tt.flags)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("expected an error containing %q, got %v", tt.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if key != tt.wantKey {
				t.Fatalf("expected key %q, got %q", tt.wantKey, key)
			}
			if key != "" && !glob.MustCompile(tt.flags.FilterKey).Match(key) {
				t.Fatalf("expected --filter-key %q to match the key %q", tt.flags.FilterKey, key)
			}
		})
	}
}

func TestDeserializeRejectsSchemaKeysWithPartitioner(t *testing.T) {
	out, _ := captureStreams(t)

	msg := &sarama.ConsumerMessage{Key: []byte("user-1"), Value: []byte("value-1")}
	filter, err := NewMessageFilter("user-1", "", nil)
	if err != nil {
		t.Fatalf("failed to create filter: %v", err)
	}

	// failingDeserializer stands in for a schema deserializer, which decodes the key
	schemaKeys := MessageDeserializerChain{&failingDeserializer{}}
	rawKeys := MessageDeserializerChain{&DefaultMessageDeserializer{}}
	withPartitioner := Flags{FilterKey: "user-1", Partitioner: "murmur2"}

	err = schemaKeys.Deserialize(msg, withPartitioner, filter)
	if err == nil || !strings.Contains(err.Error(), "--partitioner cannot be used with keys that are serialized with a schema") {
		t.Fatalf("expected --partitioner to be rejected for a schema key, got %v", err)
	}
	if isDeserializationError(err) {
		t.Fatalf("expected an error that --ignore-errors does not skip, got %v", err)
	}

	if err = schemaKeys.Deserialize(msg, Flags{FilterKey: "user-1"}, filter); err != nil {
		t.Fatalf("expected a schema key without --partitioner to be consumed, got %v", err)
	}

	if err = rawKeys.Deserialize(msg, withPartitioner, filter); err != nil {
		t.Fatalf("expected a raw key with --partitioner to be consumed, got %v", err)
	}

	if printed := strings.Count(out.String(), "value-1"); printed != 2 {
		t.Fatalf("expected the message to be printed twice, got %q", out.String())
	}
}
