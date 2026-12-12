package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	if options.jsonOutput {
		return application.writeHistoryDocument(options.since, result.Rows, emptyResult)
	}
	if err := application.writeHistoryRows(result.Rows, options.jsonLines); err != nil {
		return 1, err
	}

	return emptyResult, nil
}

// writeHistoryDocument writes every row as one JSON document.
func (application Application) writeHistoryDocument(since string, rows []evidence.Summary, emptyResult int) (int, error) {
	encoded, encodeError := json.Marshal(struct {
		SchemaVersion int                `json:"schemaVersion"`
		Since         string             `json:"since"`
		Rows          []evidence.Summary `json:"rows"`
	}{SchemaVersion: 1, Since: since, Rows: rows})
	if encodeError != nil {
		return 1, fmt.Errorf("%w", encodeError)
	}
	_, err := fmt.Fprintln(application.Stdout, string(encoded))

	return emptyResult, errors.Join(err)
}

// writeHistoryRows writes one line per row: a JSON object for --jsonl, else a key=value line.
func (application Application) writeHistoryRows(rows []evidence.Summary, jsonLines bool) error {
	write := application.writeHistoryText
	if jsonLines {
		write = application.writeHistoryJSONLine
	}
	for _, row := range rows {
		if err := write(row); err != nil {
			return err
		}
	}

	return nil
}

// writeHistoryJSONLine writes row as one JSON line.
func (application Application) writeHistoryJSONLine(row evidence.Summary) error {
	encoded, encodeError := json.Marshal(row)
	if encodeError != nil {
		return fmt.Errorf("%w", encodeError)
	}
	if _, err := fmt.Fprintln(application.Stdout, string(encoded)); err != nil {
		return fmt.Errorf("%w", err)
	}

	return nil
}

// writeHistoryText writes row as one key=value line.
func (application Application) writeHistoryText(row evidence.Summary) error {
	if _, err := fmt.Fprintf(
		application.Stdout,
		"finished=%s run=%s source=%s class=%s tier=%s outcome=%s count=%d\n",
		row.FinishedAt, row.RunID, row.Source, row.TaskClass, row.ResourceTier, row.Outcome, max(row.AggregateCount, 1),
	); err != nil {
		return fmt.Errorf("%w", err)
	}

	return nil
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
