package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/gentleman-programming/opencode-mem/internal/topic"
)

// topicKeyData is the JSON result of suggest-topic-key.
type topicKeyData struct {
	TopicKey string `json:"topic_key"`
}

func newSuggestTopicKeyCmd() *cobra.Command {
	var typ, title string
	cmd := &cobra.Command{
		Use:   "suggest-topic-key",
		Short: "Suggest a stable topic key for a memory",
		Args:  noArgs,
		RunE: command(func(cmd *cobra.Command, args []string) error {
			if typ == "" {
				return usagef("--type is required")
			}
			if title == "" {
				return usagef("--title is required")
			}
			data := topicKeyData{TopicKey: topic.SuggestTopicKey(typ, title)}
			return emit(cmd, data, func() error {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), data.TopicKey)
				return err
			})
		}),
	}
	cmd.Flags().StringVar(&typ, "type", "", "memory type")
	cmd.Flags().StringVar(&title, "title", "", "memory title")
	return cmd
}
