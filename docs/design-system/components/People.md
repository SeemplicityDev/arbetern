People are shown by name, never by an ID.

- An avatar is a round ground in `dim` with the first letters of the name. A Slack group shows "#". A person the directory cannot name shows "?" and reads "Someone".
- A row of avatars shows four at most, then a count.
- A name can arrive after the page is drawn, so nothing waits for it.
- A moment is told as how long ago it was, kept current while it is on screen, with the date and time in UTC as its title.

You provide the person's ID and a name to show until the directory answers: `person`, `face`, `faces` and `ago` from `ui/js/parts/people.ts`.
