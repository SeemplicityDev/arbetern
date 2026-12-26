A toast says what an action did, with the next step.

- It appears at the bottom of the page and leaves by itself. One that reports a failure stays until it is closed.
- It can carry one action, such as "Watch" or "Try again".
- It never carries a secret, and never the only copy of something a person needs.

You provide the text and the action: `toast` from `ui/js/lib/toast.ts`. `act` wraps a handler so that its failure is told this way.
