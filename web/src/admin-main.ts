import { createApp } from 'vue'
import AdminApp from './AdminApp.vue'
import { installPressFeedback } from './ui/motion'

installPressFeedback()
createApp(AdminApp).mount('#app')
