package files

func (f *Failure) HTTPStatus() int {
	switch f.Code {
	case "invalid_request", "version_required":
		return 400
	case "unauthorized", "permission_denied":
		return 403
	case "not_found":
		return 404
	case "invalid_operation":
		return 405
	case "exists", "offset_conflict", "invalid_state", "size_mismatch", "version_conflict", "file_changed":
		return 409
	case "cancelled":
		return 410
	case "read_only", "text_too_large":
		return 413
	case "unsupported", "invalid_text":
		return 415
	case "invalid_range":
		return 416
	case "no_space":
		return 507
	default:
		return 500
	}
}
