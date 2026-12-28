import { Controller } from "@hotwired/stimulus"

export default class extends Controller {
  static targets = ["button"]

  async copy(event) {
    const button = event.currentTarget
    const text = button.dataset.clipboardText

    try {
      await navigator.clipboard.writeText(text)
      this.showSuccess(button)
    } catch (err) {
      console.error("Failed to copy text: ", err)
    }
  }

  showSuccess(button) {
    const originalHTML = button.innerHTML
    button.innerHTML = `
      <svg class="icon-success" width="20" height="20" fill="none" stroke="currentColor" viewBox="0 0 24 24">
        <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M5 13l4 4L19 7" />
      </svg>
    `
    setTimeout(() => {
      button.innerHTML = originalHTML
    }, 2000)
  }
}
