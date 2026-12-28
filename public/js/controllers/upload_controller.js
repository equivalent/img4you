import { Controller } from "@hotwired/stimulus"

export default class extends Controller {
  static targets = ["input", "preview", "image", "dropzone"]

  connect() {
    this.boundPaste = this.paste.bind(this)
    this.boundKeydown = this.keydown.bind(this)
    document.addEventListener("paste", this.boundPaste)
    document.addEventListener("keydown", this.boundKeydown)
  }

  disconnect() {
    document.removeEventListener("paste", this.boundPaste)
    document.removeEventListener("keydown", this.boundKeydown)
  }

  keydown(event) {
    if (event.key !== "Enter" || event.shiftKey || event.altKey || event.metaKey || event.ctrlKey) return

    const target = event.target
    if (target && (target.tagName === "TEXTAREA" || target.isContentEditable)) return
    // Let buttons/links handle their own Enter activation
    if (target && (target.tagName === "BUTTON" || target.tagName === "A")) return
    if (target && target.tagName === "INPUT" && (target.type === "submit" || target.type === "button")) return

    if (!this.inputTarget.files || this.inputTarget.files.length === 0) return

    event.preventDefault()
    this.element.requestSubmit()
  }

  preview() {
    const file = this.inputTarget.files[0]
    if (!file) return

    this.showPreview(file)
  }

  dragover(event) {
    event.preventDefault()
    event.stopPropagation()
    this.dropzoneTarget.classList.add("dragover")
  }

  dragleave(event) {
    event.preventDefault()
    event.stopPropagation()
    this.dropzoneTarget.classList.remove("dragover")
  }

  openFilePicker(event) {
    // Prevent triggering if clicking on the label that already wraps the input
    if (event.target.closest('label[for]') || event.target.tagName === 'INPUT') {
      return
    }
    this.inputTarget.click()
  }

  drop(event) {
    event.preventDefault()
    event.stopPropagation()
    this.dropzoneTarget.classList.remove("dragover")

    const files = event.dataTransfer.files
    if (files.length === 0) return

    const file = files[0]
    this.handleFile(file)
  }

  paste(event) {
    const clipboardData = event.clipboardData
    if (!clipboardData) return

    const items = clipboardData.items
    if (!items) return

    for (const item of items) {
      if (item.type.startsWith("image/")) {
        event.preventDefault()
        const file = item.getAsFile()
        if (file) {
          this.handleFile(file)
        }
        return
      }
    }
  }

  handleFile(file) {
    // Validate file type
    const allowedTypes = ["image/jpeg", "image/png", "image/webp"]
    if (!allowedTypes.includes(file.type)) {
      alert("Please upload a valid image (JPEG, PNG, or WebP)")
      return
    }

    // Set the file to the input element
    const dataTransfer = new DataTransfer()
    dataTransfer.items.add(file)
    this.inputTarget.files = dataTransfer.files

    this.showPreview(file)
  }

  showPreview(file) {
    const reader = new FileReader()
    reader.onload = (e) => {
      this.imageTarget.src = e.target.result
      this.previewTarget.classList.remove("hidden")
    }
    reader.readAsDataURL(file)
  }
}
