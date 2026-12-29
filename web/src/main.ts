import { createApp } from 'vue'
import App from './App.vue'
import { installPressFeedback } from './ui/motion'

installPressFeedback()
createApp(App).mount('#app')
