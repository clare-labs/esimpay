import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

// The standalone checkout bundle: one classic script a wallet can load with a single <script> tag.
// React is bundled in. Written into dist/ next to the demo app, so build the app first.
export default defineConfig({
  plugins: [react()],
  define: { 'process.env.NODE_ENV': JSON.stringify('production') },
  build: {
    emptyOutDir: false,
    lib: {
      entry: 'src/checkout/lib.ts',
      formats: ['iife'],
      name: 'EsimPayCheckout',
      fileName: () => 'esim-pay-checkout.js',
    },
  },
})
