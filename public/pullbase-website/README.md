# pullbase.io

Static marketing site for [pullbase.io](https://pullbase.io). The files in `site/` are what gets published. There is no build step.

Deploy from this directory with Wrangler. That uploads `site/` to the `pullbase` Worker (the Worker that serves pullbase.io), including `_headers`:

```sh
npx wrangler deploy
```

Missing paths serve `404.html` (`not_found_handling = "404-page"`).
