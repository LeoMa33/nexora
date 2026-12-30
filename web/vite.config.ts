import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

export default defineConfig({
  plugins: [react()],
  build: { assetsInlineLimit: 0, target: 'es2023' },
  // En développement, l'API vient d'un serveur Nexora déjà lancé.
  server: { proxy: { '/api': { target: process.env.NEXORA_API ?? 'http://127.0.0.1:7600' } } },
})
