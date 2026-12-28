import { Application } from "@hotwired/stimulus"
import UploadController from "controllers/upload_controller"
import ThemeController from "controllers/theme_controller"
import ClipboardController from "controllers/clipboard_controller"

const application = Application.start()
application.debug = false
window.Stimulus = application

application.register("upload", UploadController)
application.register("theme", ThemeController)
application.register("clipboard", ClipboardController)

export { application }
