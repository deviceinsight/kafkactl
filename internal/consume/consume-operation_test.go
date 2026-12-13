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
	records := make([]*sarama.ConsumerMessage, len(values))
	for i, v := range values {
		records[i] = &sarama.ConsumerMessage{Offset: int64(i), Value: []byte(v)}
	}
	return drainMessages(t, flags, records...)
}

func drainMessages(t *testing.T, flags Flags, records ...*sarama.ConsumerMessage) (out, errOut *bytes.Buffer, err error) {
	t.Helper()

	out, errOut = captureStreams(t)

	filter, ferr := NewMessageFilter(flags.FilterKey, flags.FilterValue, flags.FilterHeader)
	if ferr != nil {
		t.Fatalf("failed to create filter: %v", ferr)
	}

	messages := make(chan *sarama.ConsumerMessage, len(records))
	for _, msg := range records {
		messages <- msg
	}
	close(messages)

	stopConsumers := make(chan bool, 1)
	chain := MessageDeserializerChain{&failingDeserializer{}}

	group := deserializeMessages(context.Background(), flags, messages, stopConsumers, chain, filter)
	return out, errOut, group.Wait()
}

func TestDeserializeMessages_LatestByKey(t *testing.T) {
	flags := Flags{LatestByKey: true, PrintKeys: true, Separator: "#"}
	records := []*sarama.ConsumerMessage{
		{Offset: 0, Key: []byte("key-1"), Value: []byte("value-1")},
		{Offset: 1, Key: []byte("key-2"), Value: []byte("value-start")},
		{Offset: 2, Key: []byte("key-2"), Value: []byte("value-update")},
		{Offset: 3, Key: []byte("key-3"), Value: []byte("value-start")},
		{Offset: 4, Key: []byte("key-3"), Value: nil},
		{Offset: 5, Value: []byte("orphan")},
	}

	check := func(t *testing.T, flags Flags, want string, input ...*sarama.ConsumerMessage) {
		t.Helper()
		out, warnings, err := drainMessages(t, flags, input...)
		if err != nil || warnings.Len() != 0 || out.String() != want {
			t.Fatalf("got %q, warnings %q, error %v, want %q", out, warnings, err, want)
		}
	}

	t.Run("updates and tombstones", func(t *testing.T) {
		check(t, flags, "key-1#value-1\nkey-2#value-update\n#orphan\n", records...)
	})

	t.Run("filters cannot bring back older values", func(t *testing.T) {
		filtered := flags
		filtered.FilterValue = "value-st*"
		check(t, filtered, "", records...)
	})

	t.Run("partition and offset order", func(t *testing.T) {
		input := append([]*sarama.ConsumerMessage{
			{Partition: 1, Offset: 1, Key: []byte("b"), Value: []byte("last")},
			{Partition: 1, Offset: 0, Key: []byte("a"), Value: []byte("first")},
			{Partition: 1, Offset: 2, Key: []byte("key-1"), Value: nil},
		}, records...)
		tail := flags
		tail.Tail = 2
		check(t, tail, "a#first\nb#last\n", input...)
		tail.MaxMessages = 1
		check(t, tail, "a#first\n", input...)

		limit := flags
		limit.MaxMessages = 1
		check(t, limit, "key-1#value-1\n", input...)
	})

	t.Run("empty and nil keys and values", func(t *testing.T) {
		check(t, flags, "#one\n#two\n#latest\nempty#\n#null\n",
			&sarama.ConsumerMessage{Offset: 0, Value: []byte("one")},
			&sarama.ConsumerMessage{Offset: 1, Key: []byte{}, Value: []byte("old")},
			&sarama.ConsumerMessage{Offset: 2, Value: []byte("two")},
			&sarama.ConsumerMessage{Offset: 3, Key: []byte{}, Value: []byte("latest")},
			&sarama.ConsumerMessage{Offset: 4, Key: []byte("empty"), Value: []byte{}},
			&sarama.ConsumerMessage{Offset: 5})
	})

	t.Run("only winners are decoded", func(t *testing.T) {
		input := []*sarama.ConsumerMessage{
			{Offset: 1, Key: []byte("a"), Value: []byte("good")},
			{Offset: 0, Key: []byte("a"), Value: []byte("bad")},
			{Offset: 2, Key: []byte("b"), Value: []byte("bad")},
			{Offset: 3, Key: []byte("b"), Value: nil},
		}
		ignore := flags
		ignore.IgnoreErrors = true
		check(t, ignore, "a#good\n", input...)

		input = append(input, &sarama.ConsumerMessage{Offset: 4, Key: []byte("c"), Value: []byte("bad")})
		if _, _, err := drainMessages(t, flags, input...); !isDeserializationError(err) {
			t.Fatalf("expected a deserialization error, got %v", err)
		}
		out, warnings, err := drainMessages(t, ignore, input...)
		if err != nil || out.String() != "a#good\n" || !strings.Contains(warnings.String(), "skipping message on partition 0 at offset 4") {
			t.Fatalf("got %q, warnings %q, error %v", out, warnings, err)
		}
	})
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
