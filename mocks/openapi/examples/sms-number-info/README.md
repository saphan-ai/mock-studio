# sms-number-info

A fictional SMS and number-information API (`openapi.yaml`, OpenAPI 3.1, three operations) served as a mock by `openapi-mock`.
`sendMessage` sends a text message, `getMessage` reads its delivery status, and `lookupNumber` returns what the document knows about a number.
Every number in the document is from the documentation range +15550100 through +15550199.
The setting `unknown_number` is off by default, and lookup then answers from the document's example.
Turn it on with `PUT /_mock/v1/scopes/{run_id}/settings` and `{"unknown_number":true}`: lookup and send then answer 404 with the unknown-number error the document declares. Reading a delivery status is unchanged.
Run every command below from `mocks/openapi/`, with `openapi-mock` built from `./cmd/openapi-mock`.
`mocks.manifest.json` is what `openapi-mock manifest --spec examples/sms-number-info/openapi.yaml --name sms-number-info --control-url http://127.0.0.1:9100 --out examples/sms-number-info/mocks.manifest.json` writes, and `serve` serves.
Serve it with `openapi-mock serve --spec examples/sms-number-info/openapi.yaml --name sms-number-info --control 127.0.0.1:9100`.
Check it, while it serves, with `go -C ../../conformance run ./cmd/mocks-conformance --manifest ../mocks/openapi/examples/sms-number-info/mocks.manifest.json`; it exits 0.
