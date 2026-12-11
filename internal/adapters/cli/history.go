package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	app "github.com/wahidyankf/hippo/internal/application"
	"github.com/wahidyankf/hippo/internal/domain/evidence"
	"github.com/wahidyankf/hippo/internal/status"
)

func (application Application) history(options historyOptions) (int, error) {
	if options.jsonOutput && options.jsonLines {
		return 0, status.Fail(status.CodeArgsInvalid, "--json and --jsonl are mutually exclusive")
	}
	result, emptyResult, err := application.Observer.History(app.HistoryFlags{Since: options.since, Source: options.source, Tags: options.tags, ClassFlag: options.classFlag, Tier: options.resourceTier, OutcomeFlag: options.outcomeFlag})
	if err != nil {
		return emptyResult, err
	}
	rows := result.Rows
	if options.jsonOutput {
		encoded, encodeError := json.Marshal(struct {
			SchemaVersion int                `json:"schemaVersion"`
			Since         string             `json:"since"`
			Rows          []evidence.Summary `json:"rows"`
		}{SchemaVersion: 1, Since: options.since, Rows: rows})
		if encodeError != nil {
			return 1, fmt.Errorf("%w", encodeError)
		}
		_, err = fmt.Fprintln(application.Stdout, string(encoded))
		if err != nil {
			return emptyResult, fmt.Errorf("%w", err)
		}

		return emptyResult, nil
	}
	for _, row := range rows {
		if options.jsonLines {
			encoded, encodeError := json.Marshal(row)
			if encodeError != nil {
				return 1, fmt.Errorf("%w", encodeError)
			}
			if _, err = fmt.Fprintln(application.Stdout, string(encoded)); err != nil {
				return 1, fmt.Errorf("%w", err)
			}

			continue
		}
		if _, err = fmt.Fprintf(
			application.Stdout,
			"finished=%s run=%s source=%s class=%s tier=%s outcome=%s count=%d\n",
			row.FinishedAt, row.RunID, row.Source, row.TaskClass, row.ResourceTier, row.Outcome, max(row.AggregateCount, 1),
		); err != nil {
			return 1, fmt.Errorf("%w", err)
		}
	}

	return emptyResult, nil
}

func (application Application) watch(ctx context.Context, options watchOptions) (int, error) {
	return application.Observer.Watch(ctx, statusRequest(options.statusOptions), options.interval, func(view app.StatusView) ([]byte, error) {
		output := &bytes.Buffer{}
		_, err := renderStatus(output, options.jsonOutput, view)
		return output.Bytes(), err
	}, func(value []byte) error {
		if _, err := application.Stdout.Write(value); err != nil {
			return fmt.Errorf("%w", err)
		}

		return nil
	})
}
