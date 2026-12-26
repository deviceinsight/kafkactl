package topic

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/IBM/sarama"
	"github.com/deviceinsight/kafkactl/v5/internal"
	"github.com/deviceinsight/kafkactl/v5/internal/output"
	"github.com/deviceinsight/kafkactl/v5/internal/util"
	"github.com/pkg/errors"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v2"
)

type Topic struct {
	Name              string
	ReplicationFactor int               `json:"replicationFactor" yaml:"replicationFactor"`
	Size              *int64            `json:"size,omitempty" yaml:"size,omitempty"`
	Partitions        []Partition       `json:",omitempty" yaml:",omitempty"`
	Configs           []internal.Config `json:",omitempty" yaml:",omitempty"`
}

type Partition struct {
	ID           int32
	OldestOffset int64   `json:"oldestOffset" yaml:"oldestOffset"`
	NewestOffset int64   `json:"newestOffset" yaml:"newestOffset"`
	Size         *int64  `json:"size,omitempty" yaml:"size,omitempty"`
	Leader       string  `json:",omitempty" yaml:",omitempty"`
	Replicas     []int32 `json:",omitempty" yaml:",omitempty,flow"`
	ISRs         []int32 `json:"inSyncReplicas,omitempty" yaml:"inSyncReplicas,omitempty,flow"`
}

type requestedTopicFields struct {
	partitionID       bool
	partitionOffset   bool
	partitionLeader   bool
	partitionReplicas bool
	partitionISRs     bool
	partitionSize     bool
	config            PrintConfigsParam
}

var allFields = requestedTopicFields{
	partitionID: true, partitionOffset: true, partitionLeader: true,
	partitionReplicas: true, partitionISRs: true, config: NonDefaultConfigs,
}

type GetTopicsFlags struct {
	OutputFormat string
	Size         bool
}

type CreateTopicFlags struct {
	Partitions        int32
	ReplicationFactor int16
	ValidateOnly      bool
	File              string
	Configs           []string
}

type AlterTopicFlags struct {
	Partitions        int32
	ReplicationFactor int16
	ValidateOnly      bool
	Configs           []string
}

type DeleteRecordsFlags struct {
	Offsets []string
}

type PrintConfigsParam string

const (
	NoConfigs         PrintConfigsParam = "none"
	AllConfigs        PrintConfigsParam = "all"
	NonDefaultConfigs PrintConfigsParam = "no_defaults"
)

type DescribeTopicFlags struct {
	PrintConfigs        PrintConfigsParam
	AllConfigs          bool
	SkipEmptyPartitions bool
	OutputFormat        string
	Size                bool
}

type Operation struct {
}

func (operation *Operation) CreateTopics(topics []string, flags CreateTopicFlags) error {

	var (
		err     error
		context internal.ClientContext
		admin   sarama.ClusterAdmin
	)

	if context, err = internal.CreateClientContext(); err != nil {
		return err
	}

	if admin, err = internal.CreateClusterAdmin(&context); err != nil {
		return errors.Wrap(err, "failed to create cluster admin")
	}

	topicDetails := sarama.TopicDetail{
		NumPartitions:     flags.Partitions,
		ReplicationFactor: flags.ReplicationFactor,
		ConfigEntries:     map[string]*string{},
	}

	for _, config := range flags.Configs {
		configParts := strings.Split(config, "=")
		topicDetails.ConfigEntries[configParts[0]] = &configParts[1]
	}

	if flags.File != "" {
		fileContent, err := os.ReadFile(flags.File)
		if err != nil {
			return errors.Wrap(err, "could not read topic description file")
		}

		fileTopicConfig := Topic{}
		ext := path.Ext(flags.File)
		var unmarshalErr error
		switch ext {
		case ".yml", ".yaml":
			unmarshalErr = yaml.Unmarshal(fileContent, &fileTopicConfig)
		case ".json":
			unmarshalErr = json.Unmarshal(fileContent, &fileTopicConfig)
		default:
			return errors.Wrapf(err, "unsupported file format '%s'", ext)
		}
		if unmarshalErr != nil {
			return errors.Wrap(err, "could not unmarshal config file")
		}

		numPartitions := int32(len(fileTopicConfig.Partitions))
		if flags.Partitions == 1 {
			topicDetails.NumPartitions = numPartitions
		}

		replicationFactors := map[int16]struct{}{}
		for _, partition := range fileTopicConfig.Partitions {
			replicationFactors[int16(len(partition.Replicas))] = struct{}{}
		}
		if flags.ReplicationFactor == -1 && len(replicationFactors) == 1 {
			topicDetails.ReplicationFactor = int16(len(fileTopicConfig.Partitions[0].Replicas))
		} else if flags.ReplicationFactor == -1 && len(replicationFactors) != 1 {
			output.Warnf("replication factor from file ignored. partitions have different replicaCounts.")
		}

		for _, v := range fileTopicConfig.Configs {
			if _, ok := topicDetails.ConfigEntries[v.Name]; !ok {
				topicDetails.ConfigEntries[v.Name] = &v.Value
			}
		}
	}

	for _, topic := range topics {
		if err = admin.CreateTopic(topic, &topicDetails, flags.ValidateOnly); err != nil {
			return errors.Wrap(err, "failed to create topic")
		}
		output.Infof("topic created: %s", topic)
	}
	return nil
}

func (operation *Operation) DeleteTopics(topics []string) error {

	var (
		err     error
		context internal.ClientContext
		admin   sarama.ClusterAdmin
	)

	if context, err = internal.CreateClientContext(); err != nil {
		return err
	}

	if admin, err = internal.CreateClusterAdmin(&context); err != nil {
		return errors.Wrap(err, "failed to create cluster admin")
	}

	for _, topic := range topics {
		if err = admin.DeleteTopic(topic); err != nil {
			return errors.Wrap(err, "failed to delete topic")
		}
		output.Infof("topic deleted: %s", topic)
	}
	return nil
}

func (operation *Operation) DescribeTopic(topic string, flags DescribeTopicFlags) error {

	var (
		context internal.ClientContext
		client  sarama.Client
		admin   sarama.ClusterAdmin
		err     error
		exists  bool
		t       Topic
	)

	if context, err = internal.CreateClientContext(); err != nil {
		return err
	}

	if client, err = internal.CreateClient(&context); err != nil {
		return errors.Wrap(err, "failed to create client")
	}

	if exists, err = internal.TopicExists(&client, topic); err != nil {
		return errors.Wrap(err, "failed to read topics")
	}

	if !exists {
		return errors.Errorf("topic '%s' does not exist", topic)
	}

	if admin, err = internal.CreateClusterAdmin(&context); err != nil {
		return errors.Wrap(err, "failed to create cluster admin")
	}

	fields := allFields

	if flags.AllConfigs {
		fields.config = AllConfigs
	} else {
		fields.config = NonDefaultConfigs
	}
	fields.partitionSize = flags.Size

	if t, err = readTopic(&client, &admin, topic, fields); err != nil {
		return errors.Wrap(err, "failed to read topic")
	}

	if flags.Size {
		if err := readTopicSizes(&client, &admin, &t); err != nil {
			return errors.Wrap(err, "failed to read topic sizes")
		}
	}

	return operation.printTopic(t, flags)
}

func (operation *Operation) printTopic(topic Topic, flags DescribeTopicFlags) error {

	if flags.PrintConfigs == NoConfigs {
		topic.Configs = nil
	}

	if len(topic.Configs) != 0 {
		sort.Slice(topic.Configs, func(i, j int) bool {
			return topic.Configs[i].Name < topic.Configs[j].Name
		})
	}

	if len(topic.Configs) != 0 && flags.OutputFormat != "json" && flags.OutputFormat != "yaml" {
		configTableWriter := output.CreateTableWriter()
		if err := configTableWriter.WriteHeader("CONFIG", "VALUE"); err != nil {
			return err
		}

		for _, c := range topic.Configs {
			if err := configTableWriter.Write(c.Name, c.Value); err != nil {
				return err
			}
		}

		if err := configTableWriter.Flush(); err != nil {
			return err
		}
		output.PrintStrings("")
	}

	if flags.SkipEmptyPartitions {
		partitionsWithMessages := make([]Partition, 0)
		for _, p := range topic.Partitions {
			if p.OldestOffset < p.NewestOffset {
				partitionsWithMessages = append(partitionsWithMessages, p)
			}
		}
		topic.Partitions = partitionsWithMessages
	}

	partitionTableWriter := output.CreateTableWriter()

	if flags.OutputFormat == "" || flags.OutputFormat == "wide" {
		headers := []string{"PARTITION", "OLDEST_OFFSET", "NEWEST_OFFSET", "EMPTY",
			"LEADER", "REPLICAS", "IN_SYNC_REPLICAS"}
		if flags.Size {
			headers = append(headers, "SIZE")
		}
		if err := partitionTableWriter.WriteHeader(headers...); err != nil {
			return err
		}
	} else if flags.OutputFormat != "json" && flags.OutputFormat != "yaml" {
		return errors.Errorf("unknown outputFormat: %s", flags.OutputFormat)
	}

	switch flags.OutputFormat {
	case "json", "yaml":
		return output.PrintObject(topic, flags.OutputFormat)
	case "wide", "":
		for _, p := range topic.Partitions {
			replicas := strings.Trim(strings.Join(strings.Fields(fmt.Sprint(p.Replicas)), ","), "[]")
			inSyncReplicas := strings.Trim(strings.Join(strings.Fields(fmt.Sprint(p.ISRs)), ","), "[]")
			row := []string{strconv.Itoa(int(p.ID)), strconv.Itoa(int(p.OldestOffset)),
				strconv.Itoa(int(p.NewestOffset)), strconv.FormatBool((p.NewestOffset - p.OldestOffset) <= 0), p.Leader, replicas, inSyncReplicas}
			if flags.Size {
				row = append(row, formatBytes(p.Size))
			}
			if err := partitionTableWriter.Write(row...); err != nil {
				return err
			}
		}
	}

	if flags.OutputFormat == "" || flags.OutputFormat == "wide" {
		if err := partitionTableWriter.Flush(); err != nil {
			return err
		}
	}
	return nil
}

func (operation *Operation) AlterTopic(topic string, flags AlterTopicFlags) error {

	var (
		context internal.ClientContext
		client  sarama.Client
		admin   sarama.ClusterAdmin
		err     error
		exists  bool
		t       Topic
	)

	if context, err = internal.CreateClientContext(); err != nil {
		return err
	}

	if client, err = internal.CreateClient(&context); err != nil {
		return errors.Wrap(err, "failed to create client")
	}

	if exists, err = internal.TopicExists(&client, topic); err != nil {
		return errors.Wrap(err, "failed to read topics")
	}

	if !exists {
		return errors.Errorf("topic '%s' does not exist", topic)
	}

	if admin, err = internal.CreateClusterAdmin(&context); err != nil {
		return errors.Wrap(err, "failed to create cluster admin")
	}

	if t, err = readTopic(&client, &admin, topic, allFields); err != nil {
		return errors.Wrap(err, "failed to read topic")
	}

	if flags.Partitions != 0 {
		if len(t.Partitions) > int(flags.Partitions) {
			return errors.New("Decreasing the number of partitions is not supported")
		} else if len(t.Partitions) == int(flags.Partitions) {
			return errors.Errorf("Topic already has %d partitions", flags.Partitions)
		}

		if flags.ValidateOnly {
			for len(t.Partitions) < int(flags.Partitions) {
				t.Partitions = append(t.Partitions, Partition{ID: int32(len(t.Partitions)), NewestOffset: 0, OldestOffset: 0})
			}
		} else {
			var emptyAssignment = make([][]int32, 0)

			err = admin.CreatePartitions(topic, flags.Partitions, emptyAssignment, flags.ValidateOnly)
			if err != nil {
				return errors.Errorf("Could not create partitions for topic '%s': %v", topic, err)
			}
			output.Infof("partitions have been created")
			if flags.ReplicationFactor > 0 {
				if err = waitForTopicPartitions(client, topic, flags.Partitions); err != nil {
					return errors.Wrap(err, "failed to refresh topic after creating partitions")
				}
				if t, err = readTopic(&client, &admin, topic, allFields); err != nil {
					return errors.Wrap(err, "failed to read topic after creating partitions")
				}
			}
		}
	}

	if flags.ReplicationFactor > 0 {

		availableBrokers := availableReplicaBrokers(client)

		if len(availableBrokers) == 0 {
			return errors.Errorf("no available brokers found for topic '%s'", topic)
		}

		if int(flags.ReplicationFactor) > len(availableBrokers) {
			return errors.Errorf("Replication factor for topic '%s' must not exceed the number of available brokers (%d available)", topic, len(availableBrokers))
		}

		// client.Brokers() may hold the seed broker without its rack, so use DescribeCluster
		var brokerRacks map[int32]string
		if clusterBrokers, _, err := admin.DescribeCluster(); err != nil {
			output.Warnf("unable to read broker racks, falling back to balance-only replica assignment: %v", err)
		} else {
			brokerRacks = make(map[int32]string, len(clusterBrokers))
			for _, broker := range clusterBrokers {
				brokerRacks[broker.ID()] = broker.Rack()
			}
		}

		// Only include available brokers in the replica count map.
		// Replicas on unavailable brokers will be preferentially removed by getTargetReplicas
		// because they won't have an entry in this map.
		brokerReplicaCount := make(map[int32]int)
		for _, broker := range availableBrokers {
			brokerReplicaCount[broker.ID()] = 0
		}

		for _, partition := range t.Partitions {
			for _, brokerID := range partition.Replicas {
				if _, ok := brokerReplicaCount[brokerID]; ok {
					brokerReplicaCount[brokerID]++
				}
			}
		}

		var replicaAssignment = make([][]int32, 0, int16(len(t.Partitions)))

		for _, partition := range t.Partitions {

			var replicas, err = getTargetReplicas(partition.Replicas, brokerReplicaCount, flags.ReplicationFactor, brokerRacks)
			if err != nil {
				return errors.Wrap(err, "unable to determine target replicas")
			}
			replicaAssignment = append(replicaAssignment, replicas)
		}

		for brokerID, replicaCount := range brokerReplicaCount {
			output.Debugf("broker %d now has %d replicas", brokerID, replicaCount)
		}

		if flags.ValidateOnly {
			for i := range t.Partitions {
				t.Partitions[i].Replicas = replicaAssignment[i]
			}
		} else {
			err = admin.AlterPartitionReassignments(topic, replicaAssignment)
			if err != nil {
				return errors.Errorf("Could not reassign partition replicas for topic '%s': %v", topic, err)
			}

			const maxReassignmentWait = 10 * time.Minute
			deadline := time.Now().Add(maxReassignmentWait)
			assignmentRunning := true

			for assignmentRunning {
				status, err := listTopicReassignments(admin, topic, t.Partitions)
				if err != nil {
					return errors.Errorf("Could query reassignment status for topic '%s': %v", topic, err)
				}

				assignmentRunning = false

				if statusTopic, ok := status[topic]; ok {
					for partitionID, statusPartition := range statusTopic {
						output.Infof("reassignment running for topic=%s partition=%d: replicas:%v addingReplicas:%v removingReplicas:%v",
							topic, partitionID, statusPartition.Replicas, statusPartition.AddingReplicas, statusPartition.RemovingReplicas)
						assignmentRunning = true
					}
					if assignmentRunning {
						if time.Now().After(deadline) {
							return errors.Errorf("partition reassignment for topic '%s' did not complete within %s", topic, maxReassignmentWait)
						}
						time.Sleep(5 * time.Second)
					}
				} else {
					output.Debugf("Emtpy list partition reassignment result returned (len status: %d)", len(status))
				}
			}

			output.Infof("partition replicas have been reassigned")
		}
	}

	if len(flags.Configs) > 0 {
		if flags.ValidateOnly {
			// validate only - build merged config preview without modifying the topic
			mergedConfigEntries := make(map[string]*string)
			for i, config := range t.Configs {
				mergedConfigEntries[config.Name] = &(t.Configs[i].Value)
			}

			for _, config := range flags.Configs {
				configParts := strings.SplitN(config, "=", 2)

				if len(configParts) == 2 {
					if len(configParts[1]) == 0 {
						delete(mergedConfigEntries, configParts[0])
					} else {
						mergedConfigEntries[configParts[0]] = &configParts[1]
					}
				}
			}

			t.Configs = make([]internal.Config, 0, len(mergedConfigEntries))
			for key, value := range mergedConfigEntries {
				t.Configs = append(t.Configs, internal.Config{Name: key, Value: *value})
			}
		} else {
			configEntries := make(map[string]sarama.IncrementalAlterConfigsEntry)

			for _, config := range flags.Configs {
				configParts := strings.SplitN(config, "=", 2)

				if len(configParts) == 2 {
					if len(configParts[1]) == 0 {
						configEntries[configParts[0]] = sarama.IncrementalAlterConfigsEntry{
							Operation: sarama.IncrementalAlterConfigsOperationDelete,
						}
					} else {
						configEntries[configParts[0]] = sarama.IncrementalAlterConfigsEntry{
							Operation: sarama.IncrementalAlterConfigsOperationSet,
							Value:     &configParts[1],
						}
					}
				}
			}

			if err = admin.IncrementalAlterConfig(sarama.TopicResource, topic, configEntries, flags.ValidateOnly); err != nil {
				return errors.Errorf("Could not alter topic config '%s': %v", topic, err)
			}
			output.Infof("config has been altered")
		}
	}

	if flags.ValidateOnly {
		printConfigs := NoConfigs
		if len(flags.Configs) > 0 {
			printConfigs = NonDefaultConfigs
		}
		describeFlags := DescribeTopicFlags{PrintConfigs: printConfigs}
		return operation.printTopic(t, describeFlags)
	}
	return nil
}

func (operation *Operation) ListTopicsNames() ([]string, error) {

	var (
		err     error
		context internal.ClientContext
		client  sarama.Client
		topics  []string
	)

	if context, err = internal.CreateClientContext(); err != nil {
		return nil, err
	}

	if client, err = internal.CreateClient(&context); err != nil {
		return nil, errors.Wrap(err, "failed to create client")
	}

	if topics, err = client.Topics(); err != nil {
		return nil, errors.Wrap(err, "failed to read topics")
	}
	return topics, nil
}

func (operation *Operation) CloneTopic(sourceTopic, targetTopic string) error {

	var (
		context internal.ClientContext
		client  sarama.Client
		admin   sarama.ClusterAdmin
		err     error
		exists  bool
		t       Topic
	)

	if context, err = internal.CreateClientContext(); err != nil {
		return err
	}

	if client, err = internal.CreateClient(&context); err != nil {
		return errors.Wrap(err, "failed to create client")
	}

	if exists, err = internal.TopicExists(&client, sourceTopic); err != nil {
		return errors.Wrap(err, "failed to read topics")
	}

	if !exists {
		return errors.Errorf("topic '%s' does not exist", sourceTopic)
	}

	if exists, err = internal.TopicExists(&client, targetTopic); err != nil {
		return errors.Wrap(err, "failed to read topics")
	}

	if exists {
		return errors.Errorf("topic '%s' already exists", targetTopic)
	}

	if admin, err = internal.CreateClusterAdmin(&context); err != nil {
		return errors.Wrap(err, "failed to create cluster admin")
	}

	requestedFields := requestedTopicFields{
		partitionID:       true,
		partitionReplicas: true,
		config:            NonDefaultConfigs,
	}

	if t, err = readTopic(&client, &admin, sourceTopic, requestedFields); err != nil {
		return errors.Errorf("unable to read topic %s: %v", sourceTopic, err)
	}

	topicDetail := &sarama.TopicDetail{
		NumPartitions:     int32(len(t.Partitions)),
		ReplicationFactor: int16(replicationFactor(t)),
		ConfigEntries:     make(map[string]*string, len(t.Configs)),
	}

	for _, configEntry := range t.Configs {
		topicDetail.ConfigEntries[configEntry.Name] = &configEntry.Value
	}

	if err = admin.CreateTopic(targetTopic, topicDetail, false); err != nil {
		return errors.Wrap(err, "failed to create topic")
	}

	output.Infof("topic %s cloned to %s", sourceTopic, targetTopic)

	return nil
}

func getTargetReplicas(currentReplicas []int32, brokerReplicaCount map[int32]int, targetReplicationFactor int16, brokerRacks map[int32]string) ([]int32, error) {

	replicas := currentReplicas

	for len(replicas) > int(targetReplicationFactor) {

		sort.Slice(replicas, func(i, j int) bool {
			brokerI := replicas[i]
			brokerJ := replicas[j]
			_, availableI := brokerReplicaCount[brokerI]
			_, availableJ := brokerReplicaCount[brokerJ]

			// Unavailable brokers (not in brokerReplicaCount) should be sorted to the end
			// so they are removed first when decreasing replication factor
			if availableI != availableJ {
				return availableI
			}
			rankI := replicaKeepRank(brokerI, replicas, brokerRacks)
			rankJ := replicaKeepRank(brokerJ, replicas, brokerRacks)
			if rankI != rankJ {
				return rankI < rankJ
			}
			if brokerReplicaCount[brokerI] != brokerReplicaCount[brokerJ] {
				return brokerReplicaCount[brokerI] < brokerReplicaCount[brokerJ]
			}
			return brokerI < brokerJ
		})

		lastReplica := replicas[len(replicas)-1]
		replicas = replicas[:len(replicas)-1]
		if _, ok := brokerReplicaCount[lastReplica]; ok {
			brokerReplicaCount[lastReplica]--
		}
	}

	// Strip unavailable replicas so the increase phase replaces them with available brokers.
	var availableReplicas []int32
	for _, r := range replicas {
		if _, ok := brokerReplicaCount[r]; ok {
			availableReplicas = append(availableReplicas, r)
		}
	}
	replicas = availableReplicas

	var unusedBrokerIDs []int32

	if len(replicas) < int(targetReplicationFactor) {
		for brokerID := range brokerReplicaCount {
			if !util.ContainsInt32(replicas, brokerID) {
				unusedBrokerIDs = append(unusedBrokerIDs, brokerID)
			}
		}
		if len(unusedBrokerIDs) < (int(targetReplicationFactor) - len(replicas)) {
			return nil, errors.New("not enough brokers")
		}
	}

	for len(replicas) < int(targetReplicationFactor) {

		sort.Slice(unusedBrokerIDs, func(i, j int) bool {
			brokerI := unusedBrokerIDs[i]
			brokerJ := unusedBrokerIDs[j]
			rankI := replicaAddRank(brokerI, replicas, brokerRacks)
			rankJ := replicaAddRank(brokerJ, replicas, brokerRacks)
			if rankI != rankJ {
				return rankI < rankJ
			}
			if brokerReplicaCount[brokerI] != brokerReplicaCount[brokerJ] {
				return brokerReplicaCount[brokerI] < brokerReplicaCount[brokerJ]
			}
			return brokerI > brokerJ
		})

		replicas = append(replicas, unusedBrokerIDs[0])
		brokerReplicaCount[unusedBrokerIDs[0]]++
		unusedBrokerIDs = unusedBrokerIDs[1:]
	}

	return replicas, nil
}

// replicaAddRank: lower is added first. 0 rack unused by the partition, 1 unknown rack, 2 rack already used.
func replicaAddRank(brokerID int32, replicas []int32, brokerRacks map[int32]string) int {
	rack := brokerRacks[brokerID]
	if rack == "" {
		return 1
	}
	for _, replica := range replicas {
		if brokerRacks[replica] == rack {
			return 2
		}
	}
	return 0
}

// replicaKeepRank: lower is kept. 0 unique rack, 1 unknown rack, 2 rack shared with another replica.
func replicaKeepRank(brokerID int32, replicas []int32, brokerRacks map[int32]string) int {
	rack := brokerRacks[brokerID]
	if rack == "" {
		return 1
	}
	shared := 0
	for _, replica := range replicas {
		if brokerRacks[replica] == rack {
			shared++
		}
	}
	if shared > 1 {
		return 2
	}
	return 0
}

func (operation *Operation) GetTopics(flags GetTopicsFlags) error {

	var (
		err     error
		context internal.ClientContext
		client  sarama.Client
		admin   sarama.ClusterAdmin
		topics  []string
	)

	if context, err = internal.CreateClientContext(); err != nil {
		return err
	}

	if admin, err = internal.CreateClusterAdmin(&context); err != nil {
		return errors.Wrap(err, "failed to create cluster admin")
	}

	if client, err = internal.CreateClient(&context); err != nil {
		return errors.Wrap(err, "failed to create client")
	}

	if topics, err = client.Topics(); err != nil {
		return errors.Wrap(err, "failed to read topics")
	}

	tableWriter := output.CreateTableWriter()
	var requestedFields requestedTopicFields

	switch flags.OutputFormat {
	case "":
		requestedFields = requestedTopicFields{partitionID: true, partitionReplicas: true, partitionSize: flags.Size}
		headers := []string{"TOPIC", "PARTITIONS", "REPLICATION FACTOR"}
		if flags.Size {
			headers = append(headers, "SIZE")
		}
		if err := tableWriter.WriteHeader(headers...); err != nil {
			return err
		}
	case "compact":
		tableWriter.Initialize()
	case "wide":
		requestedFields = requestedTopicFields{partitionID: true, partitionReplicas: true, partitionSize: flags.Size, config: NonDefaultConfigs}
		headers := []string{"TOPIC", "PARTITIONS", "REPLICATION FACTOR", "CONFIGS"}
		if flags.Size {
			headers = append(headers, "SIZE")
		}
		if err := tableWriter.WriteHeader(headers...); err != nil {
			return err
		}
	case "json", "yaml":
		requestedFields = allFields
		requestedFields.partitionSize = flags.Size
	default:
		return errors.Errorf("unknown outputFormat: %s", flags.OutputFormat)
	}

	topicChannel := make(chan Topic)
	errChannel := make(chan error)

	// read topics in parallel
	for _, topic := range topics {
		go func(topic string) {
			t, err := readTopic(&client, &admin, topic, requestedFields)
			if err != nil {
				output.Debugf("failed to read topic %q: %v", topic, err)
			}
			topicChannel <- t
		}(topic)
	}

	topicList := make([]Topic, 0, len(topics))
	for range topics {
		select {
		case topic := <-topicChannel:
			topicList = append(topicList, topic)
		case err := <-errChannel:
			return err
		}
	}

	sort.Slice(topicList, func(i, j int) bool {
		return topicList[i].Name < topicList[j].Name
	})

	if flags.Size {
		topicPtrs := make([]*Topic, len(topicList))
		for i := range topicList {
			topicPtrs[i] = &topicList[i]
		}
		if err := readTopicSizes(&client, &admin, topicPtrs...); err != nil {
			return errors.Wrap(err, "failed to read topic sizes")
		}
	}

	switch flags.OutputFormat {
	case "json", "yaml":
		return output.PrintObject(topicList, flags.OutputFormat)
	case "wide":
		for _, t := range topicList {
			row := []string{t.Name, strconv.Itoa(len(t.Partitions)), strconv.Itoa(t.ReplicationFactor), getConfigString(t.Configs)}
			if flags.Size {
				row = append(row, formatBytes(t.Size))
			}
			if err := tableWriter.Write(row...); err != nil {
				return err
			}
		}
	case "compact":
		for _, t := range topicList {
			if err := tableWriter.Write(t.Name); err != nil {
				return err
			}
		}
	default:
		for _, t := range topicList {
			row := []string{t.Name, strconv.Itoa(len(t.Partitions)), strconv.Itoa(t.ReplicationFactor)}
			if flags.Size {
				row = append(row, formatBytes(t.Size))
			}
			if err := tableWriter.Write(row...); err != nil {
				return err
			}
		}
	}

	if flags.OutputFormat == "wide" || flags.OutputFormat == "compact" || flags.OutputFormat == "" {
		if err := tableWriter.Flush(); err != nil {
			return err
		}
	}
	return nil
}

func (operation *Operation) DeleteRecords(topic string, flags DeleteRecordsFlags) error {

	var (
		err     error
		context internal.ClientContext
		admin   sarama.ClusterAdmin
	)

	if context, err = internal.CreateClientContext(); err != nil {
		return err
	}

	if admin, err = internal.CreateClusterAdmin(&context); err != nil {
		return errors.Wrap(err, "failed to create cluster admin")
	}

	offsets, parseErr := util.ParseOffsets(flags.Offsets)
	if parseErr != nil {
		return parseErr
	}

	return admin.DeleteRecords(topic, offsets)
}

func readTopic(client *sarama.Client, admin *sarama.ClusterAdmin, name string, requestedFields requestedTopicFields) (Topic, error) {
	var (
		err error
		ps  []int32
		led *sarama.Broker
		top = Topic{Name: name}
	)

	if !requestedFields.partitionID {
		return top, nil
	}

	if ps, err = (*client).Partitions(name); err != nil {
		return top, err
	}

	partitionChannel := make(chan Partition)

	// read partitions in parallel
	for _, p := range ps {

		go func(partitionID int32) {

			np := Partition{ID: partitionID}

			if requestedFields.partitionOffset {
				if np.OldestOffset, err = (*client).GetOffset(name, partitionID, sarama.OffsetOldest); err != nil {
					output.Warnf("unable to read oldest offset for topic %s partition %d", name, partitionID)
				}

				if np.NewestOffset, err = (*client).GetOffset(name, partitionID, sarama.OffsetNewest); err != nil {
					output.Warnf("unable to read newest offset for topic %s partition %d", name, partitionID)
				}
			}

			if requestedFields.partitionLeader {
				if led, err = (*client).Leader(name, partitionID); err != nil {
					output.Warnf("unable to read leader for topic %s partition %d", name, partitionID)
					np.Leader = "none"
				} else {
					np.Leader = led.Addr()
				}
			}

			if requestedFields.partitionReplicas {
				if np.Replicas, err = (*client).Replicas(name, partitionID); err != nil {
					output.Warnf("unable to read replicas for topic %s partition %d", name, partitionID)
				}
				// sarama can return replica IDs together with ErrReplicaNotAvailable;
				// keep those IDs but normalize them so output stays deterministic.
				sort.Slice(np.Replicas, func(i, j int) bool { return np.Replicas[i] < np.Replicas[j] })
			}

			if requestedFields.partitionISRs {
				if np.ISRs, err = (*client).InSyncReplicas(name, partitionID); err != nil {
					output.Warnf("unable to read inSyncReplicas for topic %s partition %d", name, partitionID)
				} else {
					sort.Slice(np.ISRs, func(i, j int) bool { return np.ISRs[i] < np.ISRs[j] })
				}
			}

			partitionChannel <- np
		}(p)
	}

	for range ps {
		partition := <-partitionChannel
		top.Partitions = append(top.Partitions, partition)
	}

	sort.Slice(top.Partitions, func(i, j int) bool {
		return top.Partitions[i].ID < top.Partitions[j].ID
	})

	if requestedFields.config != NoConfigs {

		topicConfig := sarama.ConfigResource{
			Type: sarama.TopicResource,
			Name: name,
		}

		if top.Configs, err = internal.ListConfigs(admin, topicConfig, requestedFields.config == AllConfigs); err != nil {
			return top, err
		}
	}

	top.ReplicationFactor = replicationFactor(top)

	return top, nil
}

func getConfigString(configs []internal.Config) string {

	var configStrings []string

	for _, config := range configs {
		configStrings = append(configStrings, fmt.Sprintf("%s=%s", config.Name, config.Value))
	}

	return strings.Trim(strings.Join(configStrings, ","), "[]")
}

// replicationFactor for topic calculated as minimal replication factor across partitions.
func replicationFactor(t Topic) int {
	var factor int
	for _, partition := range t.Partitions {
		if len(partition.Replicas) < factor || factor == 0 {
			factor = len(partition.Replicas)
		}
	}

	return factor
}

func CompleteTopicNames(_ *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {

	if len(args) != 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	topics, err := (&Operation{}).ListTopicsNames()

	if err != nil {
		return nil, cobra.ShellCompDirectiveError
	}

	return topics, cobra.ShellCompDirectiveNoFileComp
}

func FromYaml(yamlString string) (Topic, error) {
	var t Topic
	err := yaml.Unmarshal([]byte(yamlString), &t)
	return t, err
}

// readTopicSizes queries DescribeLogDirs across all brokers and populates partition and topic sizes in bytes.
func readTopicSizes(client *sarama.Client, admin *sarama.ClusterAdmin, topics ...*Topic) error {
	if len(topics) == 0 {
		return nil
	}

	brokers := (*client).Brokers()
	brokerIDs := make([]int32, 0, len(brokers))
	for _, b := range brokers {
		brokerIDs = append(brokerIDs, b.ID())
	}

	logDirs, err := (*admin).DescribeLogDirs(brokerIDs)
	if err != nil {
		return err
	}

	sizes := make(map[string]map[int32]int64)
	for _, dirs := range logDirs {
		for _, dir := range dirs {
			if dir.ErrorCode != sarama.ErrNoError {
				continue
			}
			for _, t := range dir.Topics {
				partSizes, ok := sizes[t.Topic]
				if !ok {
					partSizes = make(map[int32]int64)
					sizes[t.Topic] = partSizes
				}
				for _, p := range t.Partitions {
					if existing, exists := partSizes[p.PartitionID]; !exists || p.Size > existing {
						partSizes[p.PartitionID] = p.Size
					}
				}
			}
		}
	}

	for _, t := range topics {
		partSizes := sizes[t.Name]
		var total int64
		for i := range t.Partitions {
			pSize := partSizes[t.Partitions[i].ID]
			t.Partitions[i].Size = &pSize
			total += pSize
		}
		t.Size = &total
	}

	return nil
}

func formatBytes(size *int64) string {
	if size == nil {
		return "-"
	}
	bytes := *size
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := int64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(bytes)/float64(div), "KMGTPE"[exp])
}
