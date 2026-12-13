package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"github.com/ygo-skc/skc-go/common/v3/ygo"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	genericError = "Error occurred while querying DB"
)

var quoteRegex = regexp.MustCompile(`['"]`)

func handleQueryError(logger *slog.Logger, err error) *status.Status {
	// no rows is a caller asking for something that doesn't exist - not a server fault
	if errors.Is(err, sql.ErrNoRows) {
		logger.Warn("No results found in DB")
		return status.New(codes.NotFound, "No results found")
	}

	logger.Error("Error fetching data from DB", slog.Any("err", err))
	return status.New(codes.Internal, genericError)
}

func handleRowParsingError(logger *slog.Logger, err error) *status.Status {
	logger.Error("Error parsing data from DB", slog.Any("err", err))
	return status.New(codes.Internal, genericError)
}

func queryProductInfo(ctx context.Context, logger *slog.Logger, productID string) (*ygo.Product, *status.Status) {
	var id, locale, name, t, subType, releaseDate string

	if err := skcDBConn.QueryRowContext(ctx, productDetailsQuery, productID).Scan(&id, &locale, &name, &t, &subType, &releaseDate); err != nil {
		return nil, handleQueryError(logger, err)
	}
	return &ygo.Product{Id: id, Locale: locale, Name: name, ReleaseDate: releaseDate, Type: t, SubType: subType}, nil
}

// removes quotes from text as full text search does not handle them well
func convertToFullText(subject string) string {
	return fmt.Sprintf(`"%s"`, quoteRegex.ReplaceAllString(subject, "")) // match phrase
}

func buildVariableQuerySubjects(subjects []string) []any {
	args := make([]any, len(subjects))

	for index, subject := range subjects {
		args[index] = subject
	}

	return args
}

func variablePlaceholders(totalFields int) string {
	switch totalFields {
	case 0:
		return ""
	case 1:
		return "?"
	default:
		return fmt.Sprintf("?%s", strings.Repeat(", ?", totalFields-1))
	}
}
