# Roslyn fixture exchange

This example uses the [Roslyn fixture](../research/probes/roslyn/fixture/Fixture.slnx).
The host sends the requested signature and a digest of the declaration
file. The worker verifies the digest, matches C# source tokens without
whitespace and binds the unique declaration. It returns the matched
selector, identifier text and zero-based UTF-8 byte offset (77 here).
The host verifies the selector, the original bytes at that offset and
the edit that produces the requested name.

```json
{"jsonrpc":"2.0","id":2,"method":"rename","params":{"file":"Library/Measurements.cs","symbol":"Measurements.Measure(int, int)","sha256":"38a6603e8e2525e301450a0ed0efbdc34569201d60742feb215f6e208780b6af","newName":"Compute"}}
```

The reply is formatted here for reading. Serialize it on one line. The
example uses actual fixture file hashes and the observed Roslyn spans.

```json
{
  "jsonrpc": "2.0",
  "id": 2,
  "result": {
    "status": "ok",
    "target": {
      "project": "Library/Library.csproj",
      "file": "Library/Measurements.cs",
      "offset": 77,
      "identifier": "Measure",
      "signature": "Measurements.Measure(int, int)"
    },
    "scope": [
      {"project":"Consumer/Consumer.csproj","sources":["Consumer/Other.cs","Consumer/Usage.cs"]},
      {"project":"Library/Library.csproj","sources":["Library/Measurements.cs"]}
    ],
    "inputs": {
      "Fixture.slnx": "58dc6454e00a6cb29b635ea04fa8d6659f7352f778cebbab9fda82f92a88db17",
      "Consumer/Consumer.csproj": "37138773f8d314c45a65050a2622499518ccf76cc213d9d649063e0dcb9935fd",
      "Consumer/Other.cs": "9224fc7cd9b688d7bdf8866e493e9841de18012862359c8f5afef92cbfd11a47",
      "Consumer/Usage.cs": "26188101f8fa2cec0d0fbd4ac4b0bbce006663cdbf0d611e95b0212967e330ea",
      "Library/Library.csproj": "e2c08643e21eba9123e4b319840fec508efc44b473a7cab491d6188e5f6905ca",
      "Library/Measurements.cs": "38a6603e8e2525e301450a0ed0efbdc34569201d60742feb215f6e208780b6af"
    },
    "files": [
      {
        "path": "Consumer/Usage.cs",
        "edits": [{"start":93,"end":99,"old":"Measur","new":"Comput"}]
      },
      {
        "path": "Library/Measurements.cs",
        "edits": [{"start":77,"end":83,"old":"Measur","new":"Comput"}]
      }
    ]
  }
}
```

The common final `e` stays in the source. Only after the host writes and finalizes can it report
`files: 2` and `edits: 2` without carrying source text or the project graph.
