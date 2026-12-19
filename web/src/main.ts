import { createApp } from 'vue'
import './style.css'
import App from './App.vue'
import { loadEmbeddedPayload } from './utils/data'

const payload = loadEmbeddedPayload()
if (payload) {
  createApp(App, { payload }).mount('#app')
} else {
  const app = document.getElementById('app')
  if (app) {
    app.textContent = 'No CodeTour report data found. Run `codetour render` to generate a complete report.html.'
  }
}
