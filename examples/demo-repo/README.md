# greet

A tiny Python library used by `bloomery demo`. The demo workflow asks the
(mock) agent to add a `farewell` function with tests, gates on its outputs,
waits for a reviewer, runs the tests in a sandbox and opens a merge request.

```
python3 -m unittest discover -s tests -t .
```

`.bloomery/mock.yaml` scripts the mock harness: it says which files the
"agent" writes for each node.
