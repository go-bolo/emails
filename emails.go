package emails

import "github.com/sirupsen/logrus"

func SendEmailAsync(opts *EmailOpts) {
	go func() {
		email, err := NewEmailWithTemplate(opts)
		if err != nil {
			logrus.Error("emails.SendEmailAsync error on NewEmailWithTemplate")
		}

		err = email.Send()
		if err != nil {
			logrus.Error("emails.SendEmailAsync error on email.Send")
		}
	}()
}
