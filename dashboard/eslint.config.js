import js from '@eslint/js';
import globals from 'globals';
import reactHooks from 'eslint-plugin-react-hooks';
import reactRefresh from 'eslint-plugin-react-refresh';
import tseslint from 'typescript-eslint';

export default tseslint.config(
  {
    ignores: [
      'dist', 'dist-e2e', 'node_modules', 'test-results', 'playwright-report',
      // Vendored YADS source: pinned and hash-checked by scripts/yads-verify.mjs,
      // never edited here, so the app's lint rules do not apply to it.
      'src/yads/components', 'src/yads/lib', 'src/yads/styles',
      // Must-fail input for scripts/legacy-import-guard.sh; never built or linted.
      'scripts/fixtures',
    ],
  },
  {
    extends: [js.configs.recommended, ...tseslint.configs.recommended],
    files: ['**/*.{ts,tsx}'],
    languageOptions: {
      ecmaVersion: 2020,
      globals: globals.browser,
    },
    plugins: {
      'react-hooks': reactHooks,
      'react-refresh': reactRefresh,
    },
    rules: {
      ...reactHooks.configs.recommended.rules,
      'react-refresh/only-export-components': [
        'warn',
        { allowConstantExport: true },
      ],

      // Ban direct useEffect usage — use useMountEffect or derived state instead
      // Note: no-restricted-imports is not used because it false-positives on `import * as React`
      'no-restricted-syntax': [
        'error',
        {
          selector: "ImportSpecifier[imported.name='useEffect'][parent.source.value='react']",
          message:
            'Named import of useEffect is banned. Use derived state, event handlers, or useMountEffect() instead.',
        },
        {
          selector: "CallExpression[callee.name='useEffect']",
          message:
            'Direct use of useEffect is banned. Use derived state, event handlers, or useMountEffect() instead.',
        },
        {
          selector:
            "CallExpression[callee.object.name='React'][callee.property.name='useEffect']",
          message:
            'Direct use of React.useEffect is banned. Use derived state, event handlers, or useMountEffect() instead.',
        },
      ],
    },
  },
  {
    // Legacy UI guard (v4 T16.4), the ESLint half; scripts/legacy-import-guard.sh
    // is the grep half and also covers CSS. An entry is added here once its
    // last importer is gone, so the rule only ever tightens.
    files: ['src/**/*.{ts,tsx}'],
    rules: {
      'no-restricted-imports': [
        'error',
        {
          patterns: [
            {
              group: [
                '@radix-ui/react-avatar',
                '@radix-ui/react-collapsible',
                '@radix-ui/react-progress',
                '@radix-ui/react-scroll-area',
                '@radix-ui/react-select',
                '@radix-ui/react-tabs',
                '@radix-ui/react-tooltip',
                '@radix-ui/*',
                'class-variance-authority',
                'cmdk',
              ],
              message: 'Use YADS primitives from src/yads.',
            },
            {
              group: ['leaflet', 'leaflet-draw', 'react-leaflet', 'react-leaflet-markercluster'],
              message: 'The geography map uses MapLibre (src/components/maps, T18.3).',
            },
            { group: ['@nivo/*'], message: 'Charts use the YADS chart components (T18).' },
            {
              group: [
                '@/components/ui/*',
                '@/components/ui/AgentSelector',
                '@/components/ui/Card',
                '@/components/ui/Footer',
                '@/components/ui/avatar',
                '@/components/ui/badge',
                '@/components/ui/breadcrumb',
                '@/components/ui/collapsible',
                '@/components/ui/icons',
                '@/components/ui/progress',
                '@/components/ui/scroll-area',
                '@/components/ui/select',
                '@/components/ui/sheet',
                '@/components/ui/sidebar',
                '@/components/ui/skeleton',
                '@/components/ui/table',
                '@/components/ui/tabs',
                '@/components/ui/tooltip',
                '@/components/ui/ui-sidebar',
                '@/hooks/use-mobile',
              ],
              message: 'Legacy shadcn/ui file removed; use YADS (src/yads) or its app wrapper.',
            },
          ],
          paths: [{ name: 'sonner', message: 'Use toast from @/utils/toast (YADS Toast).' }],
        },
      ],
    },
  },
  {
    // Browser tests, their helpers and the tool configs run in Node.
    files: ['tests/ui/**/*.ts', '*.config.ts'],
    languageOptions: {
      globals: { ...globals.node, ...globals.browser },
    },
  }
);
