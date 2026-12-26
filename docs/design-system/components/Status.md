A status is always a shape and a word, never colour alone.

- Waiting on you is the only status that takes the `signal` colour. Failed and Paused itself take `failure`. Working takes `link`. Done and Paused stay grey, so that only exceptions get colour.
- The working mark turns. With reduced motion it stands still.
- A second line under the word says what a person needs to know: how long it waits, why it failed.

You provide the kind and the word: `status(kind, word)` or, with a second line, `statusBlock(kind, word, more)` from `ui/js/parts/marks.ts`. The kinds are working, waiting, asks, done, failed, paused, stopped and review.
