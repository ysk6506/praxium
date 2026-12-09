package falkorsink

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
)

// The limits of what a reply may hold: a reply of a graph query is small (the statistics), so a server that sends more is not trusted.
const (
	maxReplyBytes = 8 << 20
	maxReplyItems = 1 << 16
	maxReplyDepth = 8
)

// serverError is an error reply of the server (a line that starts with "-").
type serverError struct{ text string }

func (e *serverError) Error() string { return e.text }

// writeCommand writes one command as an array of bulk strings (RESP2).
func writeCommand(w io.Writer, args []string) error {
	bw := bufio.NewWriter(w)
	_, _ = fmt.Fprintf(bw, "*%d\r\n", len(args))
	for _, a := range args {
		_, _ = fmt.Fprintf(bw, "$%d\r\n", len(a))
		_, _ = bw.WriteString(a)
		_, _ = bw.WriteString("\r\n")
	}
	return bw.Flush()
}

// readReply reads one reply: a string, an int64, nil, a []any of replies; an error reply comes back as a *serverError.
func readReply(r *bufio.Reader) (any, error) {
	budget := maxReplyBytes
	return readValue(r, 0, &budget)
}

func readLine(r *bufio.Reader, budget *int) (string, error) {
	line, err := r.ReadString('\n')
	*budget -= len(line)
	if err != nil {
		return "", err
	}
	if *budget < 0 {
		return "", errors.New("the reply is too long")
	}
	if len(line) < 2 || line[len(line)-2] != '\r' {
		return "", errors.New("a line of the reply does not end with CRLF")
	}
	return line[:len(line)-2], nil
}

func readValue(r *bufio.Reader, depth int, budget *int) (any, error) {
	if depth > maxReplyDepth {
		return nil, errors.New("the reply is nested too deep")
	}
	line, err := readLine(r, budget)
	if err != nil {
		return nil, err
	}
	if line == "" {
		return nil, errors.New("an empty line in the reply")
	}
	body := line[1:]
	switch line[0] {
	case '+':
		return body, nil
	case '-':
		return nil, &serverError{text: body}
	case ':':
		return readInteger(body)
	case '$':
		return readBulk(r, body, budget)
	case '*':
		return readArray(r, body, depth, budget)
	}
	return nil, errors.New("the reply has a type this client does not read")
}

func readBulk(r *bufio.Reader, lenText string, budget *int) (any, error) {
	n, err := strconv.Atoi(lenText)
	if err != nil || n < -1 || n > maxReplyBytes {
		return nil, errors.New("the length of a string of the reply is not usable")
	}
	if n == -1 {
		return nil, nil
	}
	*budget -= n
	if *budget < 0 {
		return nil, errors.New("the reply is too long")
	}
	buf := make([]byte, n+2)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	if buf[n] != '\r' || buf[n+1] != '\n' {
		return nil, errors.New("a string of the reply does not end with CRLF")
	}
	return string(buf[:n]), nil
}

func readInteger(body string) (any, error) {
	n, err := strconv.ParseInt(body, 10, 64)
	if err != nil {
		return nil, errors.New("a number of the reply is not a number")
	}
	return n, nil
}

func readArray(r *bufio.Reader, lenText string, depth int, budget *int) (any, error) {
	n, err := strconv.Atoi(lenText)
	if err != nil || n < -1 || n > maxReplyItems {
		return nil, errors.New("the length of an array of the reply is not usable")
	}
	if n == -1 {
		return nil, nil
	}
	out := make([]any, 0, min(n, 64))
	for i := 0; i < n; i++ {
		v, err := readValue(r, depth+1, budget)
		var se *serverError
		if errors.As(err, &se) {
			v, err = se.text, nil // an error inside an array is data of the array
		}
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}
