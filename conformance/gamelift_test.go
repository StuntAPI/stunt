package conformance

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/gamelift"
	"github.com/aws/aws-sdk-go-v2/service/gamelift/types"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/aws/smithy-go"
)

func gameTransition(t *testing.T, base, id, status string, want int) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+"/_stunt/placements/"+id, strings.NewReader(`{"status":"`+status+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Stunt-Fixture", "1")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != want {
		t.Fatalf("transition %s to %s: %d %q, err %v", id, status, resp.StatusCode, data, err)
	}
	return string(data)
}

func TestGameLiftSDKConformance(t *testing.T) {
	ctx := t.Context()
	base := Boot(t, "gamelift-style")
	cfg := aws.Config{
		Region:           "us-west-2",
		BaseEndpoint:     &base,
		Credentials:      credentials.NewStaticCredentialsProvider("AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", ""),
		RetryMaxAttempts: 1,
	}
	client := gamelift.NewFromConfig(cfg)
	start := func(id string) {
		t.Helper()
		out, err := client.StartGameSessionPlacement(ctx, &gamelift.StartGameSessionPlacementInput{
			PlacementId: &id, GameSessionQueueName: aws.String("local"), MaximumPlayerSessionCount: aws.Int32(2),
			DesiredPlayerSessions: []types.DesiredPlayerSession{{PlayerId: aws.String("first")}},
			GameProperties:        []types.GameProperty{{Key: aws.String("mode"), Value: aws.String("practice")}},
		})
		if err != nil || out.GameSessionPlacement.Status != "PENDING" || out.GameSessionPlacement.StartTime == nil {
			t.Fatalf("start %s: %#v %v", id, out, err)
		}
	}
	start("sample")
	notification := gameTransition(t, base, "sample", "FULFILLED", 200)
	if gameTransition(t, base, "sample", "FULFILLED", 200) != notification {
		t.Fatal("duplicate completion changed the message")
	}
	gameTransition(t, base, "sample", "FAILED", 409)
	out, err := client.DescribeGameSessionPlacement(ctx, &gamelift.DescribeGameSessionPlacementInput{PlacementId: aws.String("sample")})
	if err != nil {
		t.Fatal(err)
	}
	p := out.GameSessionPlacement
	if p.Status != "FULFILLED" || p.EndTime == nil || len(p.PlacedPlayerSessions) != 1 || aws.ToInt32(p.Port) != 7777 {
		t.Fatalf("fulfilled placement: %#v", p)
	}
	var invalid *types.InvalidRequestException
	_, err = client.StopGameSessionPlacement(ctx, &gamelift.StopGameSessionPlacementInput{PlacementId: p.PlacementId})
	if !errors.As(err, &invalid) || invalid.ErrorMessage() == "" {
		t.Fatalf("cancel fulfilled placement: %v", err)
	}
	_, err = client.CreatePlayerSessions(ctx, &gamelift.CreatePlayerSessionsInput{GameSessionId: p.PlacementId, PlayerIds: []string{"second"}})
	if !errors.As(err, &invalid) || invalid.ErrorMessage() == "" {
		t.Fatalf("reservation with a placement ID: %v", err)
	}
	_, err = client.DescribeGameSessions(ctx, &gamelift.DescribeGameSessionsInput{GameSessionId: p.PlacementId})
	if !errors.As(err, &invalid) || invalid.ErrorMessage() == "" {
		t.Fatalf("lookup with a placement ID: %v", err)
	}
	var envelope struct{ Message string }
	var event struct {
		Detail struct{ GameSessionArn, Type, Port, PlayerGatewayStatus string }
	}
	if err := json.Unmarshal([]byte(notification), &envelope); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(envelope.Message), &event); err != nil || event.Detail.Type != "PlacementFulfilled" || event.Detail.Port != "7777" || event.Detail.PlayerGatewayStatus != "DISABLED" || event.Detail.GameSessionArn != *p.GameSessionArn {
		t.Fatalf("event %#v, error %v", event, err)
	}
	Record(t, "aws-sdk-go-v2", "gamelift-style", "Start and describe placement over RPCv2 CBOR, replay fulfillment and reject late cancellation")
	join := &gamelift.CreatePlayerSessionsInput{GameSessionId: p.GameSessionArn, PlayerIds: []string{"second"}}
	players, err := client.CreatePlayerSessions(ctx, join)
	if err != nil || len(players.PlayerSessions) != 1 || players.PlayerSessions[0].Status != "RESERVED" {
		t.Fatalf("reservation %#v, error %v", players, err)
	}
	_, err = client.CreatePlayerSessions(ctx, join)
	var full *types.GameSessionFullException
	if !errors.As(err, &full) || full.ErrorMessage() == "" {
		t.Fatalf("overbooking: %v", err)
	}
	list, err := client.DescribeGameSessions(ctx, &gamelift.DescribeGameSessionsInput{GameSessionId: p.GameSessionArn})
	if err != nil || len(list.GameSessions) != 1 || aws.ToInt32(list.GameSessions[0].CurrentPlayerSessionCount) != 2 {
		t.Fatalf("after overbooking: %#v %v", list, err)
	}
	start("another")
	gameTransition(t, base, "another", "FULFILLED", 200)
	search := &gamelift.SearchGameSessionsInput{AliasId: aws.String("alias-local"), Limit: aws.Int32(1), SortExpression: aws.String("creationTimeMillis ASC")}
	first, err := client.SearchGameSessions(ctx, search)
	if err != nil || len(first.GameSessions) != 1 || first.NextToken == nil || *first.GameSessions[0].GameSessionId != *p.GameSessionArn {
		t.Fatalf("first page: %#v %v", first, err)
	}
	search.NextToken = first.NextToken
	last, err := client.SearchGameSessions(ctx, search)
	if err != nil || len(last.GameSessions) != 1 || last.NextToken != nil || *last.GameSessions[0].GameSessionId == *p.GameSessionArn {
		t.Fatalf("second page: %#v %v", last, err)
	}
	// Only one caller can take the remaining seat, even with concurrent requests.
	results := make(chan error, 2)
	for _, player := range []string{"left", "right"} {
		go func() {
			_, err := client.CreatePlayerSessions(ctx, &gamelift.CreatePlayerSessionsInput{
				GameSessionId: last.GameSessions[0].GameSessionId,
				PlayerIds:     []string{player},
			})
			results <- err
		}()
	}
	one, two := <-results, <-results
	if one == nil {
		one, two = two, one
	}
	if !errors.As(one, &full) || two != nil {
		t.Fatalf("last seat: expected one success and one full game, got %v and %v", one, two)
	}

	Record(t, "aws-sdk-go-v2", "gamelift-style", "Describe and search sessions across pages, reserve the last seat under contention")
	for id, status := range map[string]string{"late": "TIMED_OUT", "cancel": "CANCELLED", "fail": "FAILED"} {
		start(id)
		gameTransition(t, base, id, status, 200)
		result, err := client.DescribeGameSessionPlacement(ctx, &gamelift.DescribeGameSessionPlacementInput{PlacementId: &id})
		if err != nil || string(result.GameSessionPlacement.Status) != status || result.GameSessionPlacement.GameSessionArn != nil {
			t.Fatalf("%s: %#v %v", status, result, err)
		}
	}
	const queueARN = "arn:aws:gamelift:us-west-2:000000000000:gamesessionqueue/local"
	pending, err := client.StartGameSessionPlacement(ctx, &gamelift.StartGameSessionPlacementInput{
		PlacementId: aws.String("queued"), GameSessionQueueName: aws.String(queueARN), MaximumPlayerSessionCount: aws.Int32(2),
	})
	if err != nil {
		t.Fatalf("queue ARN: %v", err)
	}
	stopped, err := client.StopGameSessionPlacement(ctx, &gamelift.StopGameSessionPlacementInput{PlacementId: pending.GameSessionPlacement.PlacementId})
	if err != nil || stopped.GameSessionPlacement.Status != "CANCELLED" {
		t.Fatalf("cancel pending placement: %#v %v", stopped, err)
	}
	if !strings.Contains(gameTransition(t, base, "queued", "CANCELLED", 200), queueARN) {
		t.Fatal("wrong resource in cancellation event")
	}
	Record(t, "aws-sdk-go-v2", "gamelift-style", "Cancel a pending placement by ID and verify timeout and failure outcomes")
	bad := cfg
	bad.Credentials = credentials.NewStaticCredentialsProvider("AKIAIOSFODNN7EXAMPLE", "wrong", "")
	_, err = gamelift.NewFromConfig(bad).SearchGameSessions(ctx, search)
	var api smithy.APIError
	if !errors.As(err, &api) || api.ErrorCode() != "AccessDeniedException" {
		t.Fatalf("bad signature: %v", err)
	}

	// Cross the real SQS JSON transport with the SNS envelope intact.
	cfg.BaseEndpoint = aws.String(Boot(t, "sqs-style"))
	queue := sqs.NewFromConfig(cfg)
	created, err := queue.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String("placements")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := queue.SendMessage(ctx, &sqs.SendMessageInput{QueueUrl: created.QueueUrl, MessageBody: &notification}); err != nil {
		t.Fatal(err)
	}
	received, err := queue.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{QueueUrl: created.QueueUrl})
	if err != nil || len(received.Messages) != 1 || *received.Messages[0].Body != notification {
		t.Fatalf("receive: %#v %v", received, err)
	}
	deleted, err := queue.DeleteMessageBatch(ctx, &sqs.DeleteMessageBatchInput{QueueUrl: created.QueueUrl, Entries: []sqstypes.DeleteMessageBatchRequestEntry{{Id: aws.String("one"), ReceiptHandle: received.Messages[0].ReceiptHandle}}})
	if err != nil || len(deleted.Successful) != 1 {
		t.Fatalf("delete: %#v %v", deleted, err)
	}
	Record(t, "aws-sdk-go-v2", "gamelift-style", "Send, receive and acknowledge a placement notification through SQS")
}
