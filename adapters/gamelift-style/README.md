# Amazon GameLift Servers-style simulator

Run a game backend against local placement and player-session APIs. The adapter uses synthetic credentials and never calls AWS. This unofficial simulator has no affiliation with Amazon Web Services. See the [disclaimer](DISCLAIMER).

## Start two local services

Save this as `stunt.yaml` in an empty directory.

```yaml
version: 1
network: {mode: port, base_port: 18839}
services:
  games: {adapter: "embedded:gamelift-style"}
  queue: {adapter: "embedded:sqs-style"}
```

Run `stunt plan`, then `stunt up`. Give the GameLift client the endpoint `http://127.0.0.1:18839` and the SQS client `http://127.0.0.1:18840`. Both use region `us-west-2` and the [SQS example credentials](../sqs-style/README.md). Set the credentials directly in the test client. Leave your AWS profiles unchanged.

The simulator verifies SigV4 on signed POST requests to the operation paths. It accepts Smithy RPCv2 CBOR and AWS JSON 1.1. It does not evaluate IAM policy, expiry or temporary credentials. Use only loopback endpoints.

## Exercise a placement

Create a placement with the SDK or use a curl build with SigV4 support.

```sh
curl -fsS --aws-sigv4 'aws:amz:us-west-2:gamelift' \
  --user 'AKIAIOSFODNN7EXAMPLE:wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY' \
  -H 'Content-Type: application/x-amz-json-1.1' \
  -H 'X-Amz-Target: GameLift.StartGameSessionPlacement' \
  -d '{"GameSessionQueueName":"local","MaximumPlayerSessionCount":2,"PlacementId":"sample"}' \
  http://127.0.0.1:18839/
```

The placement starts as `PENDING`. Choose its outcome with a simulator-only fixture request.

```sh
curl -fsS -H 'X-Stunt-Fixture: 1' -H 'Content-Type: application/json' \
  -d '{"status":"FULFILLED"}' http://127.0.0.1:18839/_stunt/placements/sample
```

The response is an unsigned SNS-style notification with a JSON string in `Message`. To test a consumer, use the local SQS client's `CreateQueue`, then `SendMessage` with the full fixture response as `MessageBody`. Send it twice to test redelivery. The adapter never contacts an SNS endpoint. Repeating the same outcome returns the original envelope. A different outcome returns HTTP 409.

Try `TIMED_OUT`, `CANCELLED` and `FAILED` with fresh placement IDs. These produce terminal events without allocating a session. To test authorization failures, run `stunt profile activate access-denied --service games`. Restore normal operation with `stunt profile deactivate --service games`.

## Supported operations

- `StartGameSessionPlacement` accepts a local queue name or ARN, a unique placement ID and a capacity up to 200. Desired player sessions consume capacity on fulfillment.
- `DescribeGameSessionPlacement` returns the placement and, on fulfillment, its session ARN, connection details and placed players. `StopGameSessionPlacement` cancels a pending placement. Cancelling a fulfilled placement returns `InvalidRequestException`. Fetch the resulting envelope with the cancellation fixture.
- `DescribeGameSessions` accepts a full game session ARN, `AliasId` of `alias-local` or `FleetId` of `fleet-local`. Only active sessions exist.
- `SearchGameSessions` accepts the alias or fleet. Use `creationTimeMillis ASC` or `DESC`, and optionally `hasAvailablePlayerSessions = true` or `false`. Both list operations support `Limit` and `NextToken`. Pagination is offset based and concurrent inserts can change the results.
- `CreatePlayerSessions` takes a full game session ARN and reserves up to 25 seats at once. A request exceeding the remaining capacity fails as a whole with `GameSessionFullException`.

All queues share one synthetic fleet. The local queue rejects location priority overrides. The address `127.0.0.1:7777` is metadata only. The simulator does not start game servers, manage fleet capacity, schedule by latency, expire reservations, sign SNS messages or automatically deliver notifications.

From the repository root, run `cd conformance && go test -count=1 -run TestGameLiftSDKConformance .` for the official Go SDK round trip. Compare the [placement API](https://docs.aws.amazon.com/gameliftservers/latest/apireference/API_StartGameSessionPlacement.html) and [queue event reference](https://docs.aws.amazon.com/gameliftservers/latest/developerguide/queue-events.html).
