# Containers

This session has a container engine: `docker` and `docker compose` work. Use them for the services a test suite or an app needs, such as a database or a cache.

- Images come from the registries among the download hosts of the Downloads section. Without that section, or from a registry it does not list, a pull fails by rule.
- A port a container publishes is reachable from your commands at `127.0.0.1`: after `docker run -d -p 5432:5432 ...` the service is at `127.0.0.1:5432`. Write `127.0.0.1`, not `localhost`.
- The workspace, the home directory and `/tmp` are at the same paths for the engine, so a bind mount of a path under them works. No other path of yours exists for it.
- Containers have no way out of the session: they reach each other and the ports they publish, and nothing else. An image whose build or start-up downloads something fails there, so download what it needs in the workspace first and mount or copy it in.
- Containers, images and volumes last until the session ends, and all containers share one fixed amount of memory. Start what the task needs, wait until a service accepts connections before you use it, and stop what you no longer need.
- Never run a container to get around a rule of this session.
