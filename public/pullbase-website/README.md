# pullbase.io

Static marketing site for [pullbase.io](https://pullbase.io). The files in `site/` are what gets published. `npm run build` succeeds without compiling anything.

Cloudflare Workers Builds runs from this directory. Non-production branches run `npx wrangler versions upload`, which publishes `site/` from `wrangler.toml`. Merging to `main` auto-deploys through Workers Builds.
