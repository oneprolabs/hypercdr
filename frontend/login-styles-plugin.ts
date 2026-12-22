import { createHash } from 'node:crypto';
import { posix } from 'node:path';
import postcss from 'postcss';
import type { Plugin } from 'vite';

// Keep shared rules and any selector whose console scope is ambiguous.
const consoleClass = /(?:^|[\s>+~])(?:[\w-]+)?\.(?:premium-app|premium-content|hbdr-workspace)(?=[\s>+~.#:\[\s]|$)|\.(?:hbdr-(?:dr|cluster|protect|dashboard|recovery|task|resource)-)[\w-]+/;
const ambiguousSelector = /[\\\[\]]|:(?:is|where|has|not|matches|any)\(/;

export function loginStylesPlugin(): Plugin {
  return {
    name: 'hypercdr-login-styles',
    apply: 'build',
    generateBundle: {
      order: 'post',
      handler(_options, bundle) {
        const entry = bundle['index.html'];
        if (entry?.type !== 'asset') return;

        entry.source = String(entry.source).replace(/<link rel="stylesheet"[^>]* href="([^"]+\.css)"[^>]*>/g, (tag, href: string) => {
          const originalPath = href.replace(/^\.?\//, '');
          const original = bundle[originalPath];
          if (original?.type !== 'asset') this.error(`Login stylesheet asset not found: ${href}`);
          const css = postcss.parse(String(original.source));
          css.walkRules(rule => {
            if (rule.selectors.every(selector => !ambiguousSelector.test(selector) && consoleClass.test(selector))) {
              rule.remove();
            }
          });
          const login = css.toString();
          const digest = createHash('sha256').update(login).digest('hex').slice(0, 12);
          const name = `login-${digest}.css`;
          this.emitFile({ type: 'asset', fileName: posix.join(posix.dirname(originalPath), name), source: login });
          return tag.replace('rel="stylesheet"', `rel="stylesheet" media="print" fetchpriority="high" data-hcdr-boot-styles data-hcdr-console-styles="${href}" onerror="this.dataset.hcdrStylesFailed='true'"`)
            .replace(`href="${href}"`, `href="${href.slice(0, href.lastIndexOf('/') + 1)}${name}"`);
        });
      },
    },
  };
}
