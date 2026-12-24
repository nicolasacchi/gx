package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"
)

var (
	iterProjectNum int
)

func init() {
	rootCmd.AddCommand(iterationsCmd)
	iterationsCmd.AddCommand(iterationsListCmd)
	iterationsCmd.AddCommand(iterationsCurrentCmd)

	iterationsListCmd.Flags().IntVar(&iterProjectNum, "project-number", 0, "Project number (required)")
	_ = iterationsListCmd.MarkFlagRequired("project-number")

	iterationsCurrentCmd.Flags().IntVar(&iterProjectNum, "project-number", 0, "Project number (required)")
	_ = iterationsCurrentCmd.MarkFlagRequired("project-number")
}

var iterationsCmd = &cobra.Command{
	Use:     "iterations",
	Aliases: []string{"iter"},
	Short:   "Manage project iterations (sprint equivalent)",
}

var iterationsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List iterations for a project",
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient()
		if err != nil {
			return err
		}

		query := fmt.Sprintf(`{
			organization(login: %q) {
				projectV2(number: %d) {
					fields(first: 50) {
						nodes {
							... on ProjectV2IterationField {
								id
								name
								configuration {
									iterations {
										id
										title
										startDate
										duration
									}
									completedIterations {
										id
										title
										startDate
										duration
									}
								}
							}
						}
					}
				}
			}
		}`, c.Owner(), iterProjectNum)

		data, err := c.GraphQL(context.Background(), query, nil)
		if err != nil {
			return err
		}

		var resp struct {
			Organization struct {
				ProjectV2 struct {
					Fields struct {
						Nodes []json.RawMessage `json:"nodes"`
					} `json:"fields"`
				} `json:"projectV2"`
			} `json:"organization"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			return err
		}

		var rows []map[string]any
		for _, raw := range resp.Organization.ProjectV2.Fields.Nodes {
			var field struct {
				ID            string `json:"id"`
				Name          string `json:"name"`
				Configuration *struct {
					Iterations []struct {
						ID        string `json:"id"`
						Title     string `json:"title"`
						StartDate string `json:"startDate"`
						Duration  int    `json:"duration"`
					} `json:"iterations"`
					CompletedIterations []struct {
						ID        string `json:"id"`
						Title     string `json:"title"`
						StartDate string `json:"startDate"`
						Duration  int    `json:"duration"`
					} `json:"completedIterations"`
				} `json:"configuration"`
			}
			_ = json.Unmarshal(raw, &field)
			if field.Configuration == nil {
				continue
			}
			// Active iterations
			for _, it := range field.Configuration.Iterations {
				rows = append(rows, map[string]any{
					"id":         it.ID,
					"title":      it.Title,
					"start_date": it.StartDate,
					"duration":   it.Duration,
					"state":      "active",
					"field_name": field.Name,
				})
			}
			// Completed iterations
			for _, it := range field.Configuration.CompletedIterations {
				rows = append(rows, map[string]any{
					"id":         it.ID,
					"title":      it.Title,
					"start_date": it.StartDate,
					"duration":   it.Duration,
					"state":      "completed",
					"field_name": field.Name,
				})
			}
		}

		if rows == nil {
			rows = []map[string]any{}
		}
		fmt.Fprintf(os.Stderr, "iterations: %d\n", len(rows))
		out, _ := json.Marshal(rows)
		return printData("iterations.list", out)
	},
}

var iterationsCurrentCmd = &cobra.Command{
	Use:   "current",
	Short: "Show the iteration that today's date falls in (null when there is none)",
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient()
		if err != nil {
			return err
		}

		query := fmt.Sprintf(`{
			organization(login: %q) {
				projectV2(number: %d) {
					fields(first: 50) {
						nodes {
							... on ProjectV2IterationField {
								name
								configuration {
									iterations {
										id
										title
										startDate
										duration
									}
									completedIterations {
										id
										title
										startDate
										duration
									}
								}
							}
						}
					}
				}
			}
		}`, c.Owner(), iterProjectNum)

		data, err := c.GraphQL(context.Background(), query, nil)
		if err != nil {
			return err
		}

		var resp struct {
			Organization struct {
				ProjectV2 struct {
					Fields struct {
						Nodes []json.RawMessage `json:"nodes"`
					} `json:"fields"`
				} `json:"projectV2"`
			} `json:"organization"`
		}
		_ = json.Unmarshal(data, &resp)

		for _, raw := range resp.Organization.ProjectV2.Fields.Nodes {
			var field struct {
				Configuration *struct {
					Iterations          []iteration `json:"iterations"`
					CompletedIterations []iteration `json:"completedIterations"`
				} `json:"configuration"`
			}
			_ = json.Unmarshal(raw, &field)
			if field.Configuration == nil {
				continue
			}
			// GitHub's "completed" may start before the last day ends in local
			// time, so both lists are searched.
			it := iterationOn(time.Now(), append(field.Configuration.Iterations, field.Configuration.CompletedIterations...))
			if it == nil {
				continue
			}
			out, _ := json.Marshal(map[string]any{
				"id":         it.ID,
				"title":      it.Title,
				"start_date": it.StartDate,
				"duration":   it.Duration,
			})
			return printData("", out)
		}

		fmt.Fprintln(os.Stderr, "no active iteration found")
		return printData("", json.RawMessage("null"))
	},
}

type iteration struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	StartDate string `json:"startDate"`
	Duration  int    `json:"duration"`
}

// iterationOn returns the iteration that contains the calendar date of now, or
// nil. The list also holds iterations that have not started.
func iterationOn(now time.Time, iterations []iteration) *iteration {
	today := now.Format(time.DateOnly)
	for i, it := range iterations {
		start, err := time.Parse(time.DateOnly, it.StartDate)
		if err != nil {
			continue
		}
		if it.StartDate <= today && today < start.AddDate(0, 0, it.Duration).Format(time.DateOnly) {
			return &iterations[i]
		}
	}
	return nil
}
