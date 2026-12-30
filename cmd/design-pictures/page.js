({ now, theme, mode, answers }) => {
  const Clock = Date;
  window.Date = class extends Clock {
    constructor(...parts) {
      if (parts.length) super(...parts);
      else super(now);
    }
    static now() { return now }
  };
  localStorage.setItem('arbetern-theme', theme);
  localStorage.setItem('arbetern-mode', mode);

  // The console asks its first question before a module of the guide could be loaded, so the first one loads it.
  const ask = window.fetch;
  let samples;
  window.fetch = async (...question) => {
    samples ??= import('/ui/design/sample-api.js').then(api => {
      window.fetch = ask;
      api.startSampleApi();
      const sample = window.fetch;
      window.fetch = (input, init) => {
        const answer = answers?.[new URL(input.url ?? input, location.href).pathname];
        return answer ? Promise.resolve(Response.json(answer)) : sample(input, init);
      };
    });
    await samples;
    return window.fetch(...question);
  };
}
