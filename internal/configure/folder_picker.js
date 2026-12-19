import {post} from "./ui.js";
import {installFolderPicker} from "./folder-picker.js";
export {setFolderBusy, cancelFolderChoice} from "./folder-picker.js";

installFolderPicker(async (purpose, signal) => (await post("choose-folder", {purpose}, signal)).FolderChoice);
