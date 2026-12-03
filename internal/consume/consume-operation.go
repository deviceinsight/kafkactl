package consume

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/deviceinsight/kafkactl/v5/internal/helpers/avro"
	"github.com/deviceinsight/kafkactl/v5/internal/helpers/protobuf"

	"github.com/deviceinsight/kafkactl/v5/internal/helpers"

	"golang.org/x/sync/errgroup"

	"github.com/IBM/sarama"
	"github.com/deviceinsight/kafkactl/v5/internal"
	"github.com/deviceinsight/kafkactl/v5/internal/output"
	"github.com/deviceinsight/kafkactl/v5/internal/producer"
	"github.com/gobwas/glob/syntax"
	"github.com/gobwas/glob/syntax/ast"
	"github.com/pkg/errors"
)

type Flags struct {
	PrintPartitions     bool
	PrintKeys           bool
	PrintTimestamps     bool
	PrintSchema         bool
	PrintHeaders        bool
	PrintAll            bool
	OutputFormat        string
	Separator           string
	Group               string
	Partitions          []int
	Offsets             []string
	FromBeginning       bool
	FromTimestamp       string
	ToTimestamp         string
	Tail                int
	Exit                bool
	MaxMessages         int64
	EncodeValue         string
	EncodeKey           string
	ProtoFiles          []string
	ProtoImportPaths    []string
	ProtosetFiles       []string
	ProtoMarshalOptions []string
	KeyProtoType        string
	ValueProtoType      string
	AvroSchemaFile      string
	AvroSchemaHeader    string
	IsolationLevel      string
	IgnoreErrors        bool

	FilterKey    string
	FilterValue  string
	FilterHeader map[string]string
	Partitioner  string
}

type ConsumedMessage struct {
	Partition int32
	Offset    int64
	Key       []byte
	Value     []byte
	Timestamp *time.Time
}

type Operation struct{}

func (operation *Operation) Consume(topic string, flags Flags) error {
	var (
		clientContext internal.ClientContext
		err           error
		client        sarama.Client
		topExists     bool
	)

	partitionKey, err := partitionerKey(flags)
	if err != nil {
		return err
	}

	if clientContext, err = internal.CreateClientContext(); err != nil {
		return err
	}

	config, err := internal.CreateClientConfig(&clientContext)
	if err != nil {
		return err
	}

	if err = applyConsumerConfigs(config, clientContext, flags); err != nil {
		return err
	}

	if client, err = sarama.NewClient(clientContext.Brokers, config); err != nil {
		return errors.Wrap(err, "failed to create client")
	}

	if topExists, err = internal.TopicExists(&client, topic); err != nil {
		return errors.Wrap(err, "failed to read topics")
	}

	if !topExists {
		return errors.Errorf("topic '%s' does not exist", topic)
	}

	var schemaRegistryClient *internal.CachingSchemaRegistry

	if clientContext.SchemaRegistry.URL != "" {
		schemaRegistryClient, err = internal.CreateCachingSchemaRegistry(&clientContext)
		if err != nil {
			return err
		}
	}

	deserializers, err := createDeserializerChain(topic, flags, clientContext, schemaRegistryClient)
	if err != nil {
		return err
	}

	if flags.Group != "" {
		if flags.Exit {
			return errors.New("parameters --group and --exit cannot be used together")
		}

		if flags.Tail > 0 {
			return errors.New("parameters --group and --tail cannot be used together")
		}

		if len(flags.Partitions) > 0 {
			return errors.New("parameters --group and --partitions cannot be used together")
		}

		if len(flags.Offsets) > 0 {
			return errors.New("parameters --group and --offset cannot be used together")
		}
	}

	messages := make(chan *sarama.ConsumerMessage)
	stopConsumers := make(chan bool)

	var consumer Consumer

	partitions := flags.Partitions
	if flags.Partitioner != "" {
		topicPartitions, err := client.Partitions(topic)
		if err != nil {
			return errors.Wrap(err, "failed to get the list of partitions")
		}

		partition, err := keyPartition(topic, partitionKey, flags.Partitioner, int32(len(topicPartitions)))
		if err != nil {
			return err
		}

		output.Debugf("Consuming partition %d, which the %s partitioner maps the key to", partition, flags.Partitioner)
		partitions = []int{int(partition)}
	}

	if flags.Group == "" {
		consumer, err = CreatePartitionConsumer(&client, topic, partitions)
	} else {
		consumer, err = CreateGroupConsumer(&client, topic, flags.Group)
	}

	if err != nil {
		return err
	}

	output.Debugf("Start consuming topic: %s", topic)

	ctx := helpers.CreateTerminalContext()

	if err := consumer.Start(ctx, flags, messages, stopConsumers); err != nil {
		return errors.Wrap(err, "Failed to start consumer")
	}

	messageFilter, err := NewMessageFilter(flags.FilterKey, flags.FilterValue, flags.FilterHeader)
	if err != nil {
		return err
	}

	deserializationGroup := deserializeMessages(ctx, flags, messages, stopConsumers, deserializers, messageFilter)

	if err := consumer.Wait(); err != nil {
		return errors.Wrap(err, "Failed while waiting for consumer")
	}

	close(messages)

	output.Debugf("waiting for deserialization")
	if err := deserializationGroup.Wait(); err != nil {
		return errors.Wrap(err, "Error during deserialization")
	}
	output.Debugf("deserialization finished")

	if err := consumer.Close(); err != nil {
		return errors.Wrap(err, "Failed to close consumer")
	}

	return nil
}

func createDeserializerChain(topic string, flags Flags, clientContext internal.ClientContext,
	schemaRegistryClient *internal.CachingSchemaRegistry,
) (MessageDeserializerChain, error) {
	var deserializers MessageDeserializerChain

	protobufConfig, err := addFlagsToProtobufConfig(clientContext.Protobuf, flags)
	if err != nil {
		return nil, err
	}

	if flags.AvroSchemaFile != "" || flags.AvroSchemaHeader != "" {
		source := avro.NewSchemaSource(clientContext.Avro.JSONCodec)

		avroFileDeserializer, err := CreateAvroFileMessageDeserializer(flags.AvroSchemaFile, flags.AvroSchemaHeader, source)
		if err != nil {
			return nil, err
		}
		deserializers = append(deserializers, avroFileDeserializer)
	}

	if schemaRegistryClient != nil {
		avroDeserializer := AvroMessageDeserializer{topic: topic, registry: schemaRegistryClient, jsonCodec: clientContext.Avro.JSONCodec}
		protobufDeserializer := RegistryProtobufMessageDeserializer{config: protobufConfig, registry: schemaRegistryClient}
		jsonSchemaDeserializer := JSONSchemaMessageDeserializer{topic: topic, registry: schemaRegistryClient}
		deserializers = append(deserializers, &avroDeserializer, &protobufDeserializer, &jsonSchemaDeserializer)
	}

	protoDeserializer, err := CreateProtobufMessageDeserializer(protobufConfig,
		protoreflect.FullName(flags.KeyProtoType), protoreflect.FullName(flags.ValueProtoType))
	if err != nil {
		return nil, err
	}

	return append(deserializers, protoDeserializer, &DefaultMessageDeserializer{}), nil
}

func addFlagsToProtobufConfig(protobufConfig internal.ProtobufConfig, flags Flags) (internal.ProtobufConfig, error) {

	protobufConfig.ProtosetFiles = append(flags.ProtosetFiles, protobufConfig.ProtosetFiles...)
	protobufConfig.ProtoFiles = append(flags.ProtoFiles, protobufConfig.ProtoFiles...)
	protobufConfig.ProtoImportPaths = append(flags.ProtoImportPaths, protobufConfig.ProtoImportPaths...)

	var err error

	protobufConfig.MarshalOptions, err = protobuf.ParseMarshalOptions(flags.ProtoMarshalOptions, protobufConfig.MarshalOptions)
	if err != nil {
		return protobufConfig, fmt.Errorf("error parsing protobuf marshal options: %w", err)
	}

	return protobufConfig, nil
}

func partitionerKey(flags Flags) (string, error) {
	if flags.Partitioner == "" {
		return "", nil
	}

	if flags.FilterKey == "" {
		return "", errors.New("parameter --partitioner requires --filter-key")
	}

	key, err := literalKey(flags.FilterKey)
	if err != nil {
		return "", err
	}

	if flags.KeyProtoType != "" {
		return "", errors.New("parameters --key-proto-type and --partitioner cannot be used together")
	}

	if flags.Group != "" {
		return "", errors.New("parameters --group and --partitioner cannot be used together")
	}

	if len(flags.Partitions) > 0 {
		return "", errors.New("parameters --partitions and --partitioner cannot be used together")
	}

	if _, err = producer.PartitionerForKey(flags.Partitioner); err != nil {
		return "", err
	}

	return key, nil
}

func literalKey(pattern string) (string, error) {
	// glob.Compile parses the pattern the same way, so a pattern that parses to a single text node matches only that text
	tree, err := syntax.Parse(pattern)
	if err != nil {
		return "", errors.Wrap(err, "invalid glob pattern for --filter-key")
	}

	if len(tree.Children) == 1 {
		if text, ok := tree.Children[0].Value.(ast.Text); ok {
			return text.Text, nil
		}
	}

	return "", errors.New(`parameter --partitioner requires --filter-key to be a key, not a glob pattern. Escape the characters *?[]{}\ with a backslash`)
}

func keyPartition(topic, key, partitioner string, numPartitions int32) (int32, error) {
	partitionerConstructor, err := producer.PartitionerForKey(partitioner)
	if err != nil {
		return 0, err
	}

	message := &sarama.ProducerMessage{Topic: topic, Key: sarama.StringEncoder(key)}

	partition, err := partitionerConstructor(topic).Partition(message, numPartitions)
	if err != nil {
		return 0, errors.Wrap(err, "failed to determine the partition of the key")
	}

	return partition, nil
}

func applyConsumerConfigs(config *sarama.Config, clientContext internal.ClientContext, flags Flags) error {
	var err error

	isolationLevel := clientContext.Consumer.IsolationLevel
	if flags.IsolationLevel != "" {
		isolationLevel = flags.IsolationLevel
	}

	if config.Consumer.IsolationLevel, err = parseIsolationLevel(isolationLevel); err != nil {
		return err
	}

	output.Debugf("using isolationLevel=%v", config.Consumer.IsolationLevel)

	config.Consumer.Return.Errors = true

	return nil
}

func parseIsolationLevel(isolationLevel string) (sarama.IsolationLevel, error) {
	switch strings.ToLower(isolationLevel) {
	case "":
		return sarama.ReadCommitted, nil
	case "readcommitted":
		return sarama.ReadCommitted, nil
	case "readuncommitted":
		return sarama.ReadUncommitted, nil
	default:
		return sarama.ReadCommitted, errors.Errorf("isolationLevel=%s not supported", isolationLevel)
	}
}

func deserializeMessages(ctx context.Context, flags Flags, messages <-chan *sarama.ConsumerMessage,
	stopConsumers chan<- bool, deserializers MessageDeserializerChain, filter *MessageFilter,
) *errgroup.Group {
	errorGroup, _ := errgroup.WithContext(ctx)

	if flags.Tail > 0 {
		errorGroup.Go(func() error {
			sortedMessages := make([]*sarama.ConsumerMessage, 0)

			for msg := range messages {
				sortedMessages = insertSorted(sortedMessages, msg)
				if len(sortedMessages) > flags.Tail {
					sortedMessages = sortedMessages[:flags.Tail]
				}
			}
			lastIndex := len(sortedMessages) - 1
			for i := range sortedMessages {
				msg := sortedMessages[lastIndex-i]
				if err := deserializers.Deserialize(msg, flags, filter); err != nil && !ignoreDeserializationError(flags, msg, err) {
					return err
				}
			}

			return nil
		})
	} else {
		// just print the messages
		errorGroup.Go(func() error {
			var messageCount int64
			var err error

			for msg := range messages {
				err = deserializers.Deserialize(msg, flags, filter)
				if err != nil && ignoreDeserializationError(flags, msg, err) {
					err = nil
					continue
				}
				messageCount++
				if err != nil {
					close(stopConsumers)
					break
				}
				if flags.MaxMessages > 0 && messageCount >= flags.MaxMessages {
					close(stopConsumers)
					break
				}
			}

			// drop remaining messages after break
			for range messages {
				output.Debugf("drop message")
			}

			return err
		})
	}

	return errorGroup
}

func ignoreDeserializationError(flags Flags, msg *sarama.ConsumerMessage, err error) bool {
	if !flags.IgnoreErrors || !isDeserializationError(err) {
		return false
	}
	output.Warnf("skipping message on partition %d at offset %d: %v", msg.Partition, msg.Offset, err)
	return true
}

func insertSorted(messages []*sarama.ConsumerMessage, message *sarama.ConsumerMessage) []*sarama.ConsumerMessage {
	index := sort.Search(len(messages), func(i int) bool {
		return messages[i].Timestamp.Before(message.Timestamp)
	})
	messages = append(messages, nil)
	copy(messages[index+1:], messages[index:])
	messages[index] = message
	return messages
}
